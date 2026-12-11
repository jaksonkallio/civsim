using System.Collections.Concurrent;
using System.Net;
using System.Net.Http.Headers;
using System.Text;
using System.Text.Json;
using System.Text.Json.Serialization;
using Realmkeeper.Events;
using Vintagestory.API.Common;

namespace Realmkeeper.Transport;

/// <summary>
/// Buffers events in memory and POSTs them in batches from a background task, so network I/O
/// never runs on the game thread. Failed batches are retried with exponential backoff; the
/// event ids let the backend de-duplicate if a batch is delivered more than once.
/// </summary>
public sealed class EventSink : IDisposable
{
    public const int SchemaVersion = 1;

    private static readonly JsonSerializerOptions JsonOptions = new()
    {
        PropertyNamingPolicy = JsonNamingPolicy.SnakeCaseLower,
        DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull,
    };

    private static readonly TimeSpan MaxBackoff = TimeSpan.FromSeconds(60);

    private readonly RealmkeeperConfig _config;
    private readonly ILogger _logger;
    private readonly string _modVersion;
    private readonly HttpClient? _http;

    private readonly ConcurrentQueue<GameEvent> _queue = new();
    private readonly SemaphoreSlim _wake = new(0);
    private readonly CancellationTokenSource _cts = new();
    private Task? _loop;

    // Only touched by the background loop (or by the final flush after the loop has stopped).
    private List<GameEvent>? _pending;
    private TimeSpan _backoff = TimeSpan.Zero;

    private long _enqueued, _sent, _dropped, _failedRequests;
    private string? _lastError;
    private DateTime? _lastSuccessUtc;
    private int _disposed;

    /// <summary>Resolved once the save game is loaded; used when no ServerId is configured.</summary>
    public string? WorldId { get; set; }

    public bool DryRun => _http == null;

    public EventSink(RealmkeeperConfig config, ILogger logger, string modVersion)
    {
        _config = config;
        _logger = logger;
        _modVersion = modVersion;

        if (!string.IsNullOrEmpty(config.Endpoint))
        {
            _http = new HttpClient { Timeout = TimeSpan.FromSeconds(config.RequestTimeoutSeconds) };
            _http.DefaultRequestHeaders.UserAgent.ParseAdd($"realmkeeper-mod/{modVersion}");
            if (!string.IsNullOrEmpty(config.ApiKey))
            {
                _http.DefaultRequestHeaders.Authorization = new AuthenticationHeaderValue("Bearer", config.ApiKey);
            }
        }
    }

    public void Start()
    {
        _loop = Task.Run(() => RunAsync(_cts.Token));
    }

    /// <summary>Thread-safe; cheap enough to call from game event handlers.</summary>
    public void Enqueue(GameEvent ev)
    {
        if (Volatile.Read(ref _disposed) != 0) return;

        _queue.Enqueue(ev);
        Interlocked.Increment(ref _enqueued);

        while (_queue.Count > _config.MaxQueueSize && _queue.TryDequeue(out _))
        {
            Interlocked.Increment(ref _dropped);
        }

        if (_queue.Count >= _config.MaxBatchSize) RequestFlush();
    }

    /// <summary>Wake the background loop to flush now instead of waiting for the next interval.</summary>
    public void RequestFlush()
    {
        // Racy but harmless: worst case the loop wakes one extra time.
        if (_wake.CurrentCount == 0) _wake.Release();
    }

    public string Status()
    {
        var target = DryRun ? "dry-run (logging only)" : _config.Endpoint;
        var lastOk = _lastSuccessUtc.HasValue ? $"{(DateTime.UtcNow - _lastSuccessUtc.Value).TotalSeconds:0}s ago" : "never";
        return $"target: {target}\n" +
               $"queued: {_queue.Count} (+{_pending?.Count ?? 0} in-flight)\n" +
               $"enqueued: {Interlocked.Read(ref _enqueued)}, sent: {Interlocked.Read(ref _sent)}, dropped: {Interlocked.Read(ref _dropped)}\n" +
               $"failed requests: {Interlocked.Read(ref _failedRequests)}, last success: {lastOk}\n" +
               $"last error: {_lastError ?? "none"}";
    }

    private async Task RunAsync(CancellationToken token)
    {
        while (!token.IsCancellationRequested)
        {
            var wait = _backoff > TimeSpan.Zero ? _backoff : TimeSpan.FromSeconds(_config.FlushIntervalSeconds);
            try
            {
                await _wake.WaitAsync(wait, token).ConfigureAwait(false);
                await FlushAsync(token).ConfigureAwait(false);
            }
            catch (OperationCanceledException) when (token.IsCancellationRequested)
            {
                break;
            }
            catch (Exception e)
            {
                _logger.Error("Unexpected error in event sink loop: {0}", e);
            }
        }
    }

    /// <summary>Sends batches until the queue is empty or a send fails.</summary>
    private async Task FlushAsync(CancellationToken token)
    {
        while (true)
        {
            if (_pending == null)
            {
                var batch = new List<GameEvent>(Math.Min(_queue.Count, _config.MaxBatchSize));
                while (batch.Count < _config.MaxBatchSize && _queue.TryDequeue(out var ev)) batch.Add(ev);
                if (batch.Count == 0) return;
                _pending = batch;
            }

            var result = await SendAsync(_pending, token).ConfigureAwait(false);
            switch (result)
            {
                case SendResult.Ok:
                    Interlocked.Add(ref _sent, _pending.Count);
                    _pending = null;
                    _backoff = TimeSpan.Zero;
                    _lastSuccessUtc = DateTime.UtcNow;
                    continue;

                case SendResult.Rejected:
                    // Backend says the payload itself is bad; retrying won't help.
                    Interlocked.Add(ref _dropped, _pending.Count);
                    _pending = null;
                    continue;

                default:
                    Interlocked.Increment(ref _failedRequests);
                    _backoff = _backoff == TimeSpan.Zero
                        ? TimeSpan.FromSeconds(_config.FlushIntervalSeconds)
                        : TimeSpan.FromTicks(Math.Min(_backoff.Ticks * 2, MaxBackoff.Ticks));
                    return;
            }
        }
    }

    private enum SendResult { Ok, Retry, Rejected }

    private async Task<SendResult> SendAsync(List<GameEvent> events, CancellationToken token)
    {
        var body = new EventBatch
        {
            SchemaVersion = SchemaVersion,
            ServerId = string.IsNullOrEmpty(_config.ServerId) ? WorldId ?? "unknown" : _config.ServerId,
            WorldId = WorldId,
            ModVersion = _modVersion,
            SentAt = DateTime.UtcNow,
            Events = events,
        };
        var json = JsonSerializer.Serialize(body, JsonOptions);

        if (_http == null)
        {
            _logger.Notification("(dry-run) would POST {0} event(s): {1}", events.Count, SummarizeTypes(events));
            if (_config.LogPayloads) _logger.Notification("{0}", json);
            return SendResult.Ok;
        }

        if (_config.LogPayloads) _logger.Debug("POST {0}: {1}", _config.Endpoint, json);

        try
        {
            using var content = new StringContent(json, Encoding.UTF8, "application/json");
            using var resp = await _http.PostAsync(_config.Endpoint, content, token).ConfigureAwait(false);
            if (resp.IsSuccessStatusCode) return SendResult.Ok;

            var code = (int)resp.StatusCode;
            _lastError = $"HTTP {code} {resp.ReasonPhrase} at {DateTime.UtcNow:O}";
            var retryable = code >= 500 || resp.StatusCode is HttpStatusCode.RequestTimeout or HttpStatusCode.TooManyRequests;
            if (retryable)
            {
                _logger.Warning("POST failed ({0}); will retry {1} event(s)", _lastError, events.Count);
                return SendResult.Retry;
            }

            _logger.Error("POST rejected ({0}); dropping {1} event(s)", _lastError, events.Count);
            return SendResult.Rejected;
        }
        catch (Exception e) when (e is HttpRequestException or TaskCanceledException && !token.IsCancellationRequested)
        {
            _lastError = $"{e.GetType().Name}: {e.Message} at {DateTime.UtcNow:O}";
            // Log the first failure loudly, then quietly while backing off.
            if (_backoff == TimeSpan.Zero) _logger.Warning("POST failed ({0}); will retry", _lastError);
            return SendResult.Retry;
        }
    }

    private static string SummarizeTypes(List<GameEvent> events) =>
        string.Join(", ", events.GroupBy(e => e.Type).Select(g => $"{g.Key}={g.Count()}"));

    /// <summary>Stops the loop and makes one last bounded attempt to deliver whatever is queued.</summary>
    public void Dispose()
    {
        if (Interlocked.Exchange(ref _disposed, 1) != 0) return;

        _cts.Cancel();
        try { _loop?.Wait(TimeSpan.FromSeconds(2)); } catch { /* cancelled */ }

        if (_pending != null || !_queue.IsEmpty)
        {
            _backoff = TimeSpan.Zero;
            using var finalCts = new CancellationTokenSource(TimeSpan.FromSeconds(5));
            try { FlushAsync(finalCts.Token).GetAwaiter().GetResult(); }
            catch (Exception e) { _logger.Warning("Final flush failed: {0}", e.Message); }

            var lost = _queue.Count + (_pending?.Count ?? 0);
            if (lost > 0) _logger.Warning("{0} event(s) were not delivered before shutdown", lost);
        }

        _http?.Dispose();
        _cts.Dispose();
    }

    private sealed class EventBatch
    {
        public int SchemaVersion { get; init; }
        public required string ServerId { get; init; }
        public string? WorldId { get; init; }
        public required string ModVersion { get; init; }
        public DateTime SentAt { get; init; }
        public required List<GameEvent> Events { get; init; }
    }
}
