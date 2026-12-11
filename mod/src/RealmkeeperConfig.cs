using Realmkeeper.Sessions;

namespace Realmkeeper;

/// <summary>
/// Loaded from (and written back to) ModConfig/realmkeeper.json in the server data folder.
/// Public fields are serialized by the game's config loader.
/// </summary>
public class RealmkeeperConfig
{
    public const string FileName = "realmkeeper.json";

    /// <summary>
    /// Full URL that event batches are POSTed to, e.g. "http://localhost:8080/api/v1/events".
    /// Leave empty for dry-run mode: batches are logged to the server log instead of sent.
    /// </summary>
    public string Endpoint = "";

    /// <summary>Sent as "Authorization: Bearer &lt;ApiKey&gt;" when non-empty.</summary>
    public string ApiKey = "";

    /// <summary>
    /// Stable identifier for this server, included in every batch. If empty, the world's
    /// savegame identifier is used.
    /// </summary>
    public string ServerId = "";

    /// <summary>How often queued events are flushed, in seconds.</summary>
    public int FlushIntervalSeconds = 5;

    /// <summary>Maximum events per POST. A full batch triggers an early flush.</summary>
    public int MaxBatchSize = 500;

    /// <summary>
    /// Maximum events buffered in memory (e.g. while the backend is down). Oldest events
    /// are dropped beyond this.
    /// </summary>
    public int MaxQueueSize = 50000;

    public int RequestTimeoutSeconds = 10;

    /// <summary>
    /// How often a player_snapshot is emitted for each online player. 0 disables. Frequent enough
    /// for live views; the backend stores only the latest sample per player per minute.
    /// </summary>
    public int PlayerSnapshotIntervalSeconds = 5;

    /// <summary>Include chat message text in chat_message events (otherwise only length).</summary>
    public bool IncludeChatContent = false;

    /// <summary>Log the full JSON of each batch (very noisy; for debugging).</summary>
    public bool LogPayloads = false;

    /// <summary>Event types to suppress, e.g. ["chat_message", "player_snapshot"].</summary>
    public List<string> DisabledEvents = new();

    /// <summary>The playthrough: its name, bounds, and when sessions run. See <see cref="RealmConfig"/>.</summary>
    public RealmConfig Realm = new();

    public void Sanitize()
    {
        Endpoint = Endpoint?.Trim() ?? "";
        ApiKey ??= "";
        ServerId ??= "";
        DisabledEvents ??= new();
        Realm ??= new();
        Realm.Sanitize();
        FlushIntervalSeconds = Math.Max(1, FlushIntervalSeconds);
        MaxBatchSize = Math.Clamp(MaxBatchSize, 1, 10000);
        MaxQueueSize = Math.Max(MaxBatchSize, MaxQueueSize);
        RequestTimeoutSeconds = Math.Max(1, RequestTimeoutSeconds);
        PlayerSnapshotIntervalSeconds = Math.Max(0, PlayerSnapshotIntervalSeconds);
    }
}
