namespace Realmkeeper.Sessions;

/// <summary>
/// The "Realm" section of ModConfig/realmkeeper.json: the playthrough's name, its bounds, and when
/// sessions run. Left empty, the realm is always open, as without this mod.
/// </summary>
public class RealmConfig
{
    /// <summary>The playthrough's name, e.g. "December 2026". The stats site shows it in place of the world name.</summary>
    public string Name = "";

    /// <summary>IANA time zone the schedules and dates are read in, e.g. "America/Chicago".</summary>
    public string TimeZone = "UTC";

    /// <summary>No session before this: a date ("2026-12-01", midnight local), a local time, or an instant with an offset. Empty: no bound.</summary>
    public string Start = "";

    /// <summary>No session runs past this (a session that would is cut short), in the same forms as Start. Empty: no bound.</summary>
    public string End = "";

    /// <summary>
    /// How long a player who dies is exiled, counted in session time: only time the realm is open
    /// counts, so a session ending doesn't shorten it. E.g. "1h". Empty: no exile.
    /// </summary>
    public string ExileDuration = "";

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
        ExileDuration ??= "";
        Schedules ??= new();
        Schedules.RemoveAll(s => s == null);
        WarnMinutesBefore ??= new() { 60, 15, 5, 1 };
        WarnMinutesBefore = WarnMinutesBefore.Where(m => m > 0).Distinct().OrderByDescending(m => m).ToList();
    }
}

public class SessionScheduleConfig
{
    /// <summary>
    /// Days of the week the session runs: "MON" or "Monday". A day counts if it's in this list or
    /// in DaysOfMonth; with neither set, every day. Null in code so the config loader replaces it
    /// rather than appending.
    /// </summary>
    public List<string>? DaysOfWeek;

    /// <summary>Days of the month the session runs, 1 to 31.</summary>
    public List<int>? DaysOfMonth;

    /// <summary>When the session starts, as a 24-hour local time, e.g. "19:00".</summary>
    public string At = "";

    /// <summary>How long each session lasts, e.g. "4h" or "1h30m".</summary>
    public string Duration = "";
}
