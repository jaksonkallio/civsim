using System.Globalization;

namespace CivSim.Sessions;

/// <summary>
/// A standard five-field cron expression: minute, hour, day of month, month, day of week. Each
/// field takes <c>*</c>, numbers, ranges (<c>1-5</c>), lists (<c>1,15</c>) and steps (<c>*/2</c>,
/// <c>0-30/10</c>); months and weekdays also take names (<c>JAN</c>, <c>MON</c>), and Sunday is 0 or 7.
/// As in classic cron, when both the day of month and the day of week are restricted, a day
/// matching either one matches.
///
/// Free of game types so it can be unit tested on its own.
/// </summary>
public sealed class CronExpression
{
    private static readonly string[] MonthNames = { "JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC" };
    private static readonly string[] DayNames = { "SUN", "MON", "TUE", "WED", "THU", "FRI", "SAT" };

    public string Source { get; }

    private readonly bool[] _minutes = new bool[60];
    private readonly bool[] _hours = new bool[24];
    private readonly bool[] _days = new bool[32];
    private readonly bool[] _months = new bool[13];
    private readonly bool[] _weekdays = new bool[7];
    // Classic cron's rule: a field written as "*" (even "*/2") doesn't count as restricting the day.
    private readonly bool _anyDayOfMonth;
    private readonly bool _anyWeekday;

    private CronExpression(string source, string[] f)
    {
        Source = source;
        Fill(_minutes, f[0], 0, 59, null, "minute");
        Fill(_hours, f[1], 0, 23, null, "hour");
        Fill(_days, f[2], 1, 31, null, "day of month");
        Fill(_months, f[3], 1, 12, MonthNames, "month");
        var weekdays = new bool[8];
        Fill(weekdays, f[4], 0, 7, DayNames, "day of week");
        for (var i = 0; i < 7; i++) _weekdays[i] = weekdays[i];
        if (weekdays[7]) _weekdays[0] = true; // 7 is Sunday too
        _anyDayOfMonth = f[2].StartsWith('*');
        _anyWeekday = f[4].StartsWith('*');
    }

    /// <exception cref="FormatException">The expression isn't valid; the message says why.</exception>
    public static CronExpression Parse(string expression)
    {
        var fields = (expression ?? "").Split((char[]?)null, StringSplitOptions.RemoveEmptyEntries);
        if (fields.Length != 5)
        {
            throw new FormatException($"\"{expression}\" has {fields.Length} fields; a cron expression has 5: minute hour day-of-month month day-of-week");
        }
        return new CronExpression(string.Join(' ', fields), fields);
    }

    public bool MatchesDate(DateOnly date)
    {
        if (!_months[date.Month]) return false;
        bool day = _days[date.Day], weekday = _weekdays[(int)date.DayOfWeek];
        if (_anyDayOfMonth && _anyWeekday) return true;
        if (_anyDayOfMonth) return weekday;
        if (_anyWeekday) return day;
        return day || weekday;
    }

    /// <summary>The times of day the expression fires on a matching date, earliest first.</summary>
    public IEnumerable<TimeOnly> TimesOfDay()
    {
        for (var h = 0; h < 24; h++)
        {
            if (!_hours[h]) continue;
            for (var m = 0; m < 60; m++)
            {
                if (_minutes[m]) yield return new TimeOnly(h, m);
            }
        }
    }

    /// <summary>
    /// The expression in words, e.g. "Mondays and Tuesdays at 7:00 PM" or "days 29, 30 and 31 of
    /// the month at 7:00 PM". Falls back to the expression itself when it's too intricate to read
    /// well.
    /// </summary>
    public string Describe()
    {
        var times = TimesOfDay().ToList();
        string when;
        if (times.Count == 0) return Source;
        if (times.Count <= 4) when = "at " + JoinWords(times.Select(FormatTime));
        else return Source;

        var weekdays = Enumerable.Range(0, 7).Where(d => _weekdays[d]).ToList();
        var days = Enumerable.Range(1, 31).Where(d => _days[d]).ToList();
        var months = Enumerable.Range(1, 12).Where(m => _months[m]).ToList();

        var weekdayText = weekdays.Count == 7 ? "every day" : JoinWords(weekdays.Select(d => CultureInfo.InvariantCulture.DateTimeFormat.GetDayName((DayOfWeek)d) + "s"));
        var dayText = (days.Count == 1 ? "day " : "days ") + JoinWords(days.Select(d => d.ToString(CultureInfo.InvariantCulture))) + " of the month";
        string on;
        if (_anyDayOfMonth && _anyWeekday) on = "every day";
        else if (_anyDayOfMonth) on = weekdayText;
        else if (_anyWeekday) on = dayText;
        else on = weekdayText + ", and " + dayText;

        var text = Capitalize(on) + " " + when;
        if (months.Count < 12)
        {
            text += " in " + JoinWords(months.Select(m => CultureInfo.InvariantCulture.DateTimeFormat.GetMonthName(m)));
        }
        return text;
    }

    public override string ToString() => Source;

    public static string FormatTime(TimeOnly t) => t.ToString("h:mm tt", CultureInfo.InvariantCulture);

    private static string Capitalize(string s) => s.Length == 0 ? s : char.ToUpperInvariant(s[0]) + s[1..];

    private static string JoinWords(IEnumerable<string> items)
    {
        var list = items.ToList();
        return list.Count switch
        {
            0 => "",
            1 => list[0],
            _ => string.Join(", ", list.Take(list.Count - 1)) + " and " + list[^1],
        };
    }

    private static void Fill(bool[] set, string field, int min, int max, string[]? names, string what)
    {
        foreach (var item in field.Split(','))
        {
            var rangePart = item;
            var step = 1;
            var slash = item.IndexOf('/');
            if (slash >= 0)
            {
                rangePart = item[..slash];
                if (!int.TryParse(item[(slash + 1)..], NumberStyles.None, CultureInfo.InvariantCulture, out step) || step < 1)
                {
                    throw new FormatException($"bad step in {what} field \"{field}\"");
                }
            }

            int lo, hi;
            if (rangePart == "*")
            {
                (lo, hi) = (min, max);
                // 7 is only an alias for Sunday; "*" already covers it as 0.
                if (names == DayNames) hi = 6;
            }
            else
            {
                var dash = rangePart.IndexOf('-');
                if (dash >= 0)
                {
                    lo = Value(rangePart[..dash], min, max, names, what, field);
                    hi = Value(rangePart[(dash + 1)..], min, max, names, what, field);
                    if (hi < lo) throw new FormatException($"backwards range in {what} field \"{field}\"");
                }
                else
                {
                    lo = Value(rangePart, min, max, names, what, field);
                    // "5/15" means from 5 to the end in steps of 15.
                    hi = slash >= 0 ? max : lo;
                }
            }
            for (var v = lo; v <= hi; v += step) set[v] = true;
        }
    }

    private static int Value(string s, int min, int max, string[]? names, string what, string field)
    {
        if (names != null)
        {
            var i = Array.FindIndex(names, n => string.Equals(n, s, StringComparison.OrdinalIgnoreCase));
            // Month names are 1-based; weekday names 0-based.
            if (i >= 0) return names == MonthNames ? i + 1 : i;
        }
        if (!int.TryParse(s, NumberStyles.None, CultureInfo.InvariantCulture, out var v) || v < min || v > max)
        {
            throw new FormatException($"{what} field \"{field}\": \"{s}\" isn't a value from {min} to {max}");
        }
        return v;
    }
}
