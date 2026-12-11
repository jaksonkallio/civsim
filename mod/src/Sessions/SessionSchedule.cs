using System.Globalization;

namespace Realmkeeper.Sessions;

/// <summary>
/// One recurring session: the days it runs, the local time it starts, and how long it lasts. A
/// day counts if it's one of <see cref="DaysOfWeek"/> or one of <see cref="DaysOfMonth"/>; with
/// neither set, every day counts. Several start times a day are several schedules.
///
/// Free of game types so it can be unit tested on its own.
/// </summary>
public sealed class SessionSchedule
{
    public IReadOnlySet<DayOfWeek> DaysOfWeek { get; }
    public IReadOnlySet<int> DaysOfMonth { get; }
    public TimeOnly At { get; }
    public TimeSpan Duration { get; }

    public SessionSchedule(IEnumerable<DayOfWeek> daysOfWeek, IEnumerable<int> daysOfMonth, TimeOnly at, TimeSpan duration)
    {
        DaysOfWeek = daysOfWeek.ToHashSet();
        DaysOfMonth = daysOfMonth.ToHashSet();
        At = at;
        Duration = duration;
    }

    /// <exception cref="FormatException">The config is invalid; the message says why.</exception>
    public static SessionSchedule FromConfig(SessionScheduleConfig c) => new(
        (c.DaysOfWeek ?? new()).Select(ParseDayOfWeek),
        (c.DaysOfMonth ?? new()).Select(d => d is >= 1 and <= 31 ? d : throw new FormatException($"DaysOfMonth: {d} isn't a day from 1 to 31")),
        ParseTime(c.At),
        RealmSchedule.ParseDuration(c.Duration));

    public bool RunsOn(DateOnly date) =>
        (DaysOfWeek.Count == 0 && DaysOfMonth.Count == 0) || DaysOfWeek.Contains(date.DayOfWeek) || DaysOfMonth.Contains(date.Day);

    /// <summary>When the schedule runs, in words: "Mondays and Tuesdays at 7:00 PM", "Days 29, 30 and 31 of the month at 7:00 PM".</summary>
    public string Describe()
    {
        // Monday first, as a week is usually read.
        var weekdays = Enumerable.Range(1, 7).Select(d => (DayOfWeek)(d % 7)).Where(DaysOfWeek.Contains).ToList();
        var days = DaysOfMonth.Order().ToList();
        var parts = new List<string>();
        if (weekdays.Count == 7) parts.Add("Every day");
        else if (weekdays.Count > 0) parts.Add(JoinWords(weekdays.Select(d => d + "s")));
        if (days.Count > 0) parts.Add((days.Count == 1 ? "day " : "days ") + JoinWords(days.Select(d => d.ToString(CultureInfo.InvariantCulture))) + " of the month");
        var on = parts.Count == 0 ? "Every day" : string.Join(", and ", parts);
        return char.ToUpperInvariant(on[0]) + on[1..] + " at " + FormatTime(At);
    }

    public static string FormatTime(TimeOnly t) => t.ToString("h:mm tt", CultureInfo.InvariantCulture);

    private static DayOfWeek ParseDayOfWeek(string s)
    {
        var name = (s ?? "").Trim();
        foreach (var d in Enum.GetValues<DayOfWeek>())
        {
            var full = d.ToString();
            if (name.Equals(full, StringComparison.OrdinalIgnoreCase) || name.Equals(full[..3], StringComparison.OrdinalIgnoreCase)) return d;
        }
        throw new FormatException($"DaysOfWeek: \"{s}\" isn't a day of the week, e.g. \"MON\" or \"Monday\"");
    }

    private static readonly string[] TimeFormats = { "H:mm", "HH:mm" };

    private static TimeOnly ParseTime(string? s)
    {
        if (TimeOnly.TryParseExact((s ?? "").Trim(), TimeFormats, CultureInfo.InvariantCulture, DateTimeStyles.None, out var t)) return t;
        throw new FormatException($"At: \"{s}\" should be a 24-hour time like \"19:00\"");
    }

    private static string JoinWords(IEnumerable<string> items)
    {
        var list = items.ToList();
        return list.Count <= 1 ? string.Concat(list) : string.Join(", ", list.Take(list.Count - 1)) + " and " + list[^1];
    }
}
