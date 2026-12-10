using CivSim.Events;
using CivSim.Transport;
using Vintagestory.API.Common;
using Vintagestory.API.Server;

namespace CivSim.Sessions;

/// <summary>
/// Keeps the realm to its schedule: players can only be in the world while a session runs. A
/// player who joins outside a session is turned away with when the next one starts; players
/// online are warned as a session nears its end, and sent away when it ends. Players with the
/// <see cref="AnytimePrivilege"/> (admins, by default) come and go as they like.
///
/// The schedule lives here, in the mod config, rather than in the stats backend, so the server
/// keeps to it whether or not the backend is reachable. It is reported to the backend at startup
/// and hourly as a realm_schedule event, so the site can show it.
/// </summary>
public sealed class SessionGate
{
    /// <summary>Lets a player join outside sessions. Granted to admins automatically.</summary>
    public const string AnytimePrivilege = "joinanytime";

    /// <summary>How often the gate checks whether a session has ended or is about to.</summary>
    private const int TickMs = 10_000;

    /// <summary>How far ahead the realm_schedule report lists sessions.</summary>
    private static readonly TimeSpan ReportAhead = TimeSpan.FromDays(42);
    private const int ReportMaxSessions = 200;
    private const int ReportIntervalMs = 60 * 60 * 1000;

    private readonly ICoreServerAPI _api;
    private readonly RealmConfig _config;
    private readonly EventSink _sink;
    private readonly bool _reportDisabled;
    private readonly ILogger _log;

    /// <summary>Null when the realm config is invalid: then nothing is enforced.</summary>
    private readonly RealmSchedule? _schedule;

    /// <summary>The end of the session the warnings below were given for.</summary>
    private DateTime? _warnedSessionEnd;
    private readonly HashSet<int> _warned = new();

    /// <summary>Players this gate sent away, so their player_leave can say why.</summary>
    private readonly Dictionary<string, string> _sentAway = new();

    public SessionGate(ICoreServerAPI api, CivSimConfig config, EventSink sink, ILogger log)
    {
        _api = api;
        _config = config.Realm;
        _sink = sink;
        _log = log;
        _reportDisabled = config.DisabledEvents.Contains(EventTypes.RealmSchedule, StringComparer.OrdinalIgnoreCase);
        try
        {
            _schedule = RealmSchedule.FromConfig(_config);
        }
        catch (FormatException e)
        {
            _log.Error("Realm schedule in ModConfig/{0} is invalid, so it is NOT enforced: {1}", CivSimConfig.FileName, e.Message);
        }
    }

    /// <summary>Whether the schedule is valid and actually limits when players can join.</summary>
    public bool Enforced => _schedule is { IsUnrestricted: false };

    public void Register()
    {
        _api.Permissions.RegisterPrivilege(AnytimePrivilege, "Join the realm outside its scheduled sessions");

        // Registered before EventHooks' handlers, so a refused player is gone before anything is recorded.
        _api.Event.PlayerJoin += p => Guard(() => OnPlayerJoin(p));
        _api.Event.ServerRunPhase(EnumServerRunPhase.RunGame, () => Guard(() =>
        {
            Report();
            if (_schedule != null) _log.Notification("Realm schedule: {0}", Describe(_schedule.StateAt(DateTime.UtcNow)));
        }));
        _api.Event.RegisterGameTickListener(_ => Guard(Tick), TickMs);
        _api.Event.RegisterGameTickListener(_ => Guard(Report), ReportIntervalMs);

        _api.ChatCommands.Create("realm")
            .WithDescription("When the realm is open: the next sessions and the schedule")
            .RequiresPrivilege(Privilege.chat)
            .HandleWith(_ => TextCommandResult.Success(StatusText()));
    }

    /// <summary>Whether this player may be in the world right now.</summary>
    public bool Admits(IServerPlayer player) =>
        !Enforced || _schedule!.StateAt(DateTime.UtcNow).IsOpen || player.HasPrivilege(AnytimePrivilege);

    /// <summary>Why the gate sent this player away ("session_end" or "closed"), if it did; forgets it.</summary>
    public string? TakeSentAwayReason(string playerUid) => _sentAway.Remove(playerUid, out var reason) ? reason : null;

    private void OnPlayerJoin(IServerPlayer player)
    {
        if (Admits(player)) return;
        SendAway(player, "closed", ClosedMessage(_schedule!.StateAt(DateTime.UtcNow)));
    }

    private void Tick()
    {
        if (!Enforced) return;
        var now = DateTime.UtcNow;
        var state = _schedule!.StateAt(now);

        if (state.IsOpen)
        {
            if (state.ClosesAt is not { } closes) return;
            if (_warnedSessionEnd != closes)
            {
                _warnedSessionEnd = closes;
                _warned.Clear();
            }
            var left = closes - now;
            var due = _config.WarnMinutesBefore!.Where(m => left <= TimeSpan.FromMinutes(m) && _warned.Add(m)).ToList();
            if (due.Count > 0)
            {
                var minutes = Math.Max(1, (int)Math.Ceiling(left.TotalMinutes));
                _api.BroadcastMessageToAllGroups(
                    $"The session ends in {RealmSchedule.FormatDuration(TimeSpan.FromMinutes(minutes))}.",
                    EnumChatType.Notification);
            }
            return;
        }

        foreach (var p in _api.World.AllOnlinePlayers)
        {
            if (p is IServerPlayer sp && !sp.HasPrivilege(AnytimePrivilege))
            {
                SendAway(sp, "session_end", "The session has ended. " + ClosedMessage(state));
            }
        }
    }

    private void SendAway(IServerPlayer player, string reason, string message)
    {
        _sentAway[player.PlayerUID] = reason;
        _log.Notification("Sending {0} away ({1})", player.PlayerName, reason);
        player.Disconnect(message);
    }

    /// <summary>What a player is told when the realm is closed.</summary>
    private string ClosedMessage(RealmState state)
    {
        var s = _schedule!;
        var realm = s.Name == "" ? "The realm" : $"The realm of {s.Name}";
        return state.Phase switch
        {
            RealmPhase.Ended => $"{realm} has ended. Thank you for playing!",
            RealmPhase.NotStarted when state.NextOpensAt is { } next => $"{realm} opens {When(next)}.",
            _ when state.NextOpensAt is { } next => $"The realm is resting. The next session begins {When(next)}.",
            _ => "The realm is closed.",
        };
    }

    /// <summary>"on Tuesday, December 8 at 7:00 PM (America/Chicago), in 2 days 4 hours".</summary>
    private string When(DateTime utc) =>
        $"on {_schedule!.FormatLocal(utc)} ({_schedule.Zone.Id}), in {RealmSchedule.FormatDuration(RoundUpToMinute(utc - DateTime.UtcNow))}";

    private static TimeSpan RoundUpToMinute(TimeSpan t) => TimeSpan.FromMinutes(Math.Ceiling(Math.Max(0, t.TotalMinutes)));

    private string Describe(RealmState state) => state.Phase switch
    {
        RealmPhase.Open when state.ClosesAt is { } closes => $"open, until {_schedule!.FormatLocal(closes)}",
        RealmPhase.Open => "open",
        _ => ClosedMessage(state),
    };

    private string StatusText()
    {
        if (_schedule == null) return "The realm's schedule is misconfigured, so the realm is open. Ask an admin to check the server log.";
        var s = _schedule;
        if (s.IsUnrestricted) return "The realm has no schedule: it's always open.";

        var now = DateTime.UtcNow;
        var state = s.StateAt(now);
        var lines = new List<string>();
        if (s.Name != "") lines.Add($"Realm: {s.Name}");
        lines.Add(state.IsOpen
            ? state.ClosesAt is { } closes ? $"The realm is open until {s.FormatLocal(closes)}, for {RealmSchedule.FormatDuration(RoundUpToMinute(closes - now))} more." : "The realm is open."
            : ClosedMessage(state));

        var upcoming = s.Windows(now, now + RealmSchedule.LookAhead).Where(w => w.Start > now).Take(5).ToList();
        if (upcoming.Count > 0)
        {
            lines.Add($"Next sessions ({s.Zone.Id}):");
            lines.AddRange(upcoming.Select(w => $"  {s.FormatLocal(w.Start)}, for {RealmSchedule.FormatDuration(w.End - w.Start)}"));
        }
        foreach (var sch in s.Schedules)
        {
            lines.Add($"Schedule: {sch.Describe()}, for {RealmSchedule.FormatDuration(sch.Duration)}");
        }
        return string.Join("\n", lines);
    }

    /// <summary>Tells the backend the realm's schedule and its coming sessions.</summary>
    private void Report()
    {
        if (_reportDisabled) return;
        var now = DateTime.UtcNow;
        var s = _schedule;
        var data = new Dictionary<string, object?>
        {
            ["realm"] = string.IsNullOrWhiteSpace(_config.Name) ? null : _config.Name.Trim(),
            ["enforced"] = Enforced,
        };
        if (s != null)
        {
            data["time_zone"] = s.Zone.Id;
            data["starts_at"] = s.Start;
            data["ends_at"] = s.End;
            data["schedules"] = s.Schedules.Select(x => new Dictionary<string, object?>
            {
                // Monday first, as in Describe.
                ["days_of_week"] = x.DaysOfWeek.OrderBy(d => ((int)d + 6) % 7).Select(d => d.ToString()[..3].ToUpperInvariant()).ToList(),
                ["days_of_month"] = x.DaysOfMonth.Order().ToList(),
                ["at"] = x.At.ToString("HH:mm", System.Globalization.CultureInfo.InvariantCulture),
                ["duration_minutes"] = (int)x.Duration.TotalMinutes,
                ["description"] = x.Describe(),
            }).ToList();
            data["sessions"] = s.Windows(now, now + ReportAhead).Take(ReportMaxSessions).Select(w => new Dictionary<string, object?>
            {
                // Open-ended bounds have no time to report.
                ["starts_at"] = w.Start == DateTime.MinValue ? null : w.Start,
                ["ends_at"] = w.End == DateTime.MaxValue ? null : w.End,
            }).ToList();
        }
        _sink.Enqueue(new GameEvent { Type = EventTypes.RealmSchedule, Data = data });
    }

    private void Guard(Action action)
    {
        try
        {
            action();
        }
        catch (Exception e)
        {
            _log.Error("Realm schedule: {0}", e);
        }
    }
}
