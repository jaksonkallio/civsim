namespace CivSim.Sessions;

/// <summary>
/// The "Realm" section of ModConfig/civsim.json: the playthrough's name, its bounds, and when
/// sessions run. Left empty, the realm is always open, as without this mod.
/// </summary>
public class RealmConfig
{
    /// <summary>The playthrough's name, e.g. "December 2026". The stats site shows it in place of the world name.</summary>
    public string Name = "";

    /// <summary>IANA time zone the schedule's cron expressions and dates are read in, e.g. "America/Chicago".</summary>
    public string TimeZone = "UTC";

    /// <summary>No session before this: a date ("2026-12-01", midnight local), a local time, or an instant with an offset. Empty: no bound.</summary>
    public string Start = "";

    /// <summary>No session runs past this (a session that would is cut short), in the same forms as Start. Empty: no bound.</summary>
    public string End = "";

    /// <summary>Recurring sessions. Empty: the realm is open throughout its bounds.</summary>
    public List<SessionScheduleConfig> Schedules = new();

    /// <summary>
    /// Minutes before a session ends to warn players online. Null in code so that the config
    /// loader replaces the list rather than appending to a default (see Sanitize).
    /// </summary>
    public List<int>? WarnMinutesBefore;

    public void Sanitize()
    {
        Name ??= "";
        TimeZone ??= "UTC";
        Start ??= "";
        End ??= "";
        Schedules ??= new();
        Schedules.RemoveAll(s => s == null);
        WarnMinutesBefore ??= new() { 15, 5, 1 };
        WarnMinutesBefore = WarnMinutesBefore.Where(m => m > 0).Distinct().OrderByDescending(m => m).ToList();
    }
}

public class SessionScheduleConfig
{
    /// <summary>When sessions start: five-field cron (minute hour day-of-month month day-of-week), e.g. "0 19 * * MON,TUE".</summary>
    public string Cron = "";

    /// <summary>How long each session lasts, e.g. "4h" or "1h30m".</summary>
    public string Duration = "";
}
