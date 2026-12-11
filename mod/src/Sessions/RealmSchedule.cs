using System.Globalization;
using System.Text.RegularExpressions;

namespace Realmkeeper.Sessions;

/// <summary>A span of time when the realm is open. Times are UTC; End is exclusive.</summary>
public sealed record SessionWindow(DateTime Start, DateTime End);

/// <summary>Where the realm stands at a moment.</summary>
public enum RealmPhase
{
    /// <summary>A session is running (or the realm has no schedule at all).</summary>
    Open,
    /// <summary>Before the realm's start.</summary>
    NotStarted,
    /// <summary>Between sessions.</summary>
    Resting,
    /// <summary>After the realm's end, or no session will ever come again.</summary>
    Ended,
}

/// <param name="ClosesAt">When the running session ends; null if open with no end in sight.</param>
/// <param name="NextOpensAt">When the next session starts, if closed and one is coming.</param>
public sealed record RealmState(RealmPhase Phase, DateTime? ClosesAt, DateTime? NextOpensAt)
{
    public bool IsOpen => Phase == RealmPhase.Open;
}

/// <summary>
/// When the realm is open to players: optional bounds (no session before Start or past End) and
/// any number of recurring sessions, each a set of days, a start time and a duration, read in the
/// realm's time zone. Overlapping sessions merge into one, and a session running past End
/// is cut short there.
///
/// With no schedules the realm is open throughout its bounds, and with no bounds either it is
/// always open (<see cref="IsUnrestricted"/>).
///
/// Free of game types so it can be unit tested on its own.
/// </summary>
public sealed class RealmSchedule
{
    /// <summary>How far ahead to look for the next session: a little over a year, so a yearly schedule is found.</summary>
    public static readonly TimeSpan LookAhead = TimeSpan.FromDays(400);

    public string Name { get; }
    public TimeZoneInfo Zone { get; }
    public DateTime? Start { get; }
    public DateTime? End { get; }
    public IReadOnlyList<SessionSchedule> Schedules { get; }

    /// <summary>How much session time a player who dies must sit out; null when exile is off.</summary>
    public TimeSpan? Exile { get; }

    public RealmSchedule(string name, TimeZoneInfo zone, DateTime? start, DateTime? end, IReadOnlyList<SessionSchedule> schedules, TimeSpan? exile = null)
    {
        if (start.HasValue && end.HasValue && end <= start) throw new FormatException("the realm's End must be after its Start");
        Name = name;
        Zone = zone;
        Start = start;
        End = end;
        Schedules = schedules;
        Exile = exile;
    }

    public bool IsUnrestricted => Schedules.Count == 0 && Start == null && End == null;

    /// <summary>Builds the schedule from the mod config.</summary>
    /// <exception cref="FormatException">Something in the config is invalid; the message says what.</exception>
    public static RealmSchedule FromConfig(RealmConfig c)
    {
        TimeZoneInfo zone;
        var zoneId = string.IsNullOrWhiteSpace(c.TimeZone) ? "UTC" : c.TimeZone.Trim();
        try
        {
            zone = TimeZoneInfo.FindSystemTimeZoneById(zoneId);
        }
        catch (Exception e) when (e is TimeZoneNotFoundException or InvalidTimeZoneException)
        {
            throw new FormatException($"TimeZone: \"{zoneId}\" isn't a time zone this server knows, e.g. \"America/Chicago\". (On NixOS the server may need TZDIR set.)");
        }

        var schedules = new List<SessionSchedule>();
        for (var i = 0; i < (c.Schedules?.Count ?? 0); i++)
        {
            var s = c.Schedules![i];
            try
            {
                schedules.Add(SessionSchedule.FromConfig(s));
            }
            catch (FormatException e)
            {
                throw new FormatException($"Schedules[{i}]: {e.Message}");
            }
        }

        return new RealmSchedule(
            c.Name?.Trim() ?? "",
            zone,
            ParseBound(c.Start, zone, "Start"),
            ParseBound(c.End, zone, "End"),
            schedules,
            string.IsNullOrWhiteSpace(c.ExileDuration) ? null : ParseExile(c.ExileDuration));
    }

    /// <summary>
    /// The sessions overlapping [from, to), merged and cut to the realm's bounds, earliest first.
    /// A session that began before <paramref name="from"/> is included whole.
    /// </summary>
    public List<SessionWindow> Windows(DateTime from, DateTime to)
    {
        var windows = new List<SessionWindow>();
        if (IsUnrestricted || to <= from) return windows;

        if (Schedules.Count == 0)
        {
            windows.Add(new SessionWindow(Start ?? DateTime.MinValue, End ?? DateTime.MaxValue));
        }
        else
        {
            var longest = Schedules.Max(s => s.Duration);
            // A day either side covers any time zone's offset from UTC.
            var firstDay = DateOnly.FromDateTime(from - longest).AddDays(-1);
            var lastDay = DateOnly.FromDateTime(to).AddDays(1);
            foreach (var schedule in Schedules)
            {
                for (var day = firstDay; day <= lastDay; day = day.AddDays(1))
                {
                    if (!schedule.RunsOn(day)) continue;
                    var local = day.ToDateTime(schedule.At, DateTimeKind.Unspecified);
                    // A start that falls in a daylight-saving gap never happens that day.
                    if (Zone.IsInvalidTime(local)) continue;
                    var start = TimeZoneInfo.ConvertTimeToUtc(local, Zone);
                    windows.Add(new SessionWindow(start, start + schedule.Duration));
                }
            }
        }

        var merged = new List<SessionWindow>();
        foreach (var w in windows.OrderBy(w => w.Start))
        {
            var start = Start.HasValue && w.Start < Start ? Start.Value : w.Start;
            var end = End.HasValue && w.End > End ? End.Value : w.End;
            if (end <= start) continue;
            if (merged.Count > 0 && start <= merged[^1].End)
            {
                if (end > merged[^1].End) merged[^1] = merged[^1] with { End = end };
                continue;
            }
            merged.Add(new SessionWindow(start, end));
        }
        return merged.Where(w => w.End > from && w.Start < to).ToList();
    }

    /// <summary>
    /// When a player who died at <paramref name="diedAt"/> may return: once <paramref name="exile"/> of
    /// session time has passed, counting only time the realm is open. A death outside a session
    /// starts counting at the next one. Null if the realm ends first.
    /// </summary>
    public DateTime? ExileEndsAt(DateTime diedAt, TimeSpan exile)
    {
        // Always open: session time is real time.
        if (IsUnrestricted) return diedAt + exile;

        var left = exile;
        foreach (var w in Windows(diedAt, diedAt + LookAhead))
        {
            var from = w.Start > diedAt ? w.Start : diedAt;
            if (w.End == DateTime.MaxValue || w.End - from >= left) return from + left;
            left -= w.End - from;
        }
        return null;
    }

    public RealmState StateAt(DateTime now)
    {
        if (IsUnrestricted) return new RealmState(RealmPhase.Open, null, null);

        var windows = Windows(now, now + LookAhead);
        var current = windows.FirstOrDefault(w => w.Start <= now);
        if (current != null)
        {
            return new RealmState(RealmPhase.Open, current.End == DateTime.MaxValue ? null : current.End, null);
        }
        var next = windows.FirstOrDefault()?.Start;
        if (End.HasValue && now >= End) return new RealmState(RealmPhase.Ended, null, null);
        if (Start.HasValue && now < Start) return new RealmState(RealmPhase.NotStarted, null, next);
        return new RealmState(next == null ? RealmPhase.Ended : RealmPhase.Resting, null, next);
    }

    /// <summary>A UTC time as the realm's local time, e.g. "Tuesday, December 8 at 7:00 PM".</summary>
    public string FormatLocal(DateTime utc)
    {
        var local = TimeZoneInfo.ConvertTimeFromUtc(utc, Zone);
        return local.ToString("dddd, MMMM d", CultureInfo.InvariantCulture) + " at " + SessionSchedule.FormatTime(TimeOnly.FromDateTime(local));
    }

    /// <summary>A duration in words, e.g. "4 hours", "1 hour 30 minutes".</summary>
    public static string FormatDuration(TimeSpan d)
    {
        var parts = new List<string>();
        var days = (int)d.TotalDays;
        if (days > 0) parts.Add(days == 1 ? "1 day" : $"{days} days");
        if (d.Hours > 0) parts.Add(d.Hours == 1 ? "1 hour" : $"{d.Hours} hours");
        if (d.Minutes > 0) parts.Add(d.Minutes == 1 ? "1 minute" : $"{d.Minutes} minutes");
        return parts.Count == 0 ? "less than a minute" : string.Join(" ", parts.Take(2));
    }

    private static readonly Regex DurationPattern = new(@"^\s*(?:(\d+)\s*d)?\s*(?:(\d+)\s*h)?\s*(?:(\d+)\s*m)?\s*$", RegexOptions.IgnoreCase);

    private static TimeSpan ParseExile(string s)
    {
        try
        {
            return ParseDuration(s);
        }
        catch (FormatException e)
        {
            throw new FormatException("ExileDuration: " + e.Message);
        }
    }

    /// <summary>Parses "4h", "90m", "1h30m", "2d".</summary>
    public static TimeSpan ParseDuration(string? s)
    {
        var m = DurationPattern.Match(s ?? "");
        if (!m.Success || (!m.Groups[1].Success && !m.Groups[2].Success && !m.Groups[3].Success))
        {
            throw new FormatException($"Duration \"{s}\" should look like \"4h\", \"90m\" or \"1h30m\"");
        }
        int Part(int g) => m.Groups[g].Success ? int.Parse(m.Groups[g].Value, CultureInfo.InvariantCulture) : 0;
        var d = new TimeSpan(Part(1), Part(2), Part(3), 0);
        if (d <= TimeSpan.Zero) throw new FormatException($"Duration \"{s}\" must be longer than zero");
        return d;
    }

    private static readonly string[] LocalFormats = { "yyyy-MM-dd", "yyyy-MM-dd'T'HH:mm", "yyyy-MM-dd'T'HH:mm:ss", "yyyy-MM-dd HH:mm" };

    /// <summary>
    /// Parses a bound: a date ("2026-12-01", midnight in the realm's time zone), a local time
    /// ("2026-12-01T19:00"), or an exact instant with an offset ("2026-12-01T19:00:00-06:00").
    /// Empty means no bound.
    /// </summary>
    private static DateTime? ParseBound(string? s, TimeZoneInfo zone, string what)
    {
        if (string.IsNullOrWhiteSpace(s)) return null;
        s = s.Trim();
        if (DateTime.TryParseExact(s, LocalFormats, CultureInfo.InvariantCulture, DateTimeStyles.None, out var local))
        {
            local = DateTime.SpecifyKind(local, DateTimeKind.Unspecified);
            // Midnight can fall in a daylight-saving gap in a few zones; the hour after it is meant.
            while (zone.IsInvalidTime(local)) local = local.AddMinutes(30);
            return TimeZoneInfo.ConvertTimeToUtc(local, zone);
        }
        if (DateTimeOffset.TryParse(s, CultureInfo.InvariantCulture, DateTimeStyles.None, out var exact))
        {
            return exact.UtcDateTime;
        }
        throw new FormatException($"{what}: \"{s}\" should be a date like \"2026-12-01\" or a time like \"2026-12-01T19:00\"");
    }
}
