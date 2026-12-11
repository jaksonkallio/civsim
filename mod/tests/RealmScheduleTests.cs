using Realmkeeper.Sessions;
using Xunit;

namespace Realmkeeper.Tests;

/// <summary>Builders for schedule configs, as they'd be written in realmkeeper.json.</summary>
internal static class Schedules
{
    public static SessionScheduleConfig Weekly(string days, string at, string duration) =>
        new() { DaysOfWeek = days.Split(',').ToList(), At = at, Duration = duration };

    public static SessionScheduleConfig Monthly(string days, string at, string duration) =>
        new() { DaysOfMonth = days.Split(',').Select(int.Parse).ToList(), At = at, Duration = duration };

    public static SessionScheduleConfig Daily(string at, string duration) => new() { At = at, Duration = duration };
}

public class SessionScheduleTests
{
    private static SessionSchedule Parse(SessionScheduleConfig c) => SessionSchedule.FromConfig(c);

    [Fact]
    public void DaysOfWeekByShortOrFullName()
    {
        var s = Parse(Schedules.Weekly("MON,tuesday", "19:00", "4h"));
        Assert.True(s.RunsOn(new DateOnly(2026, 12, 7)));  // Monday
        Assert.True(s.RunsOn(new DateOnly(2026, 12, 8)));  // Tuesday
        Assert.False(s.RunsOn(new DateOnly(2026, 12, 9))); // Wednesday
        Assert.Equal(new TimeOnly(19, 0), s.At);
        Assert.Equal(TimeSpan.FromHours(4), s.Duration);
    }

    [Fact]
    public void DaysOfMonth()
    {
        var s = Parse(Schedules.Monthly("29,30,31", "19:00", "4h"));
        Assert.True(s.RunsOn(new DateOnly(2026, 12, 30)));
        Assert.False(s.RunsOn(new DateOnly(2026, 12, 28)));
        Assert.False(s.RunsOn(new DateOnly(2027, 2, 28)));
    }

    [Fact]
    public void BothKindsOfDayMatchEither()
    {
        var s = Parse(new SessionScheduleConfig { DaysOfWeek = new() { "FRI" }, DaysOfMonth = new() { 13 }, At = "0:00", Duration = "1h" });
        Assert.True(s.RunsOn(new DateOnly(2026, 12, 13))); // a Sunday, but the 13th
        Assert.True(s.RunsOn(new DateOnly(2026, 12, 4)));  // a Friday
        Assert.False(s.RunsOn(new DateOnly(2026, 12, 5)));
    }

    [Fact]
    public void NoDaysMeansEveryDay()
    {
        var s = Parse(Schedules.Daily("12:30", "1h"));
        Assert.True(s.RunsOn(new DateOnly(2026, 12, 5)));
        Assert.True(s.RunsOn(new DateOnly(2026, 12, 6)));
    }

    [Theory]
    [InlineData("DaysOfWeek", "FUNDAY")]
    [InlineData("DaysOfWeek", "")]
    [InlineData("DaysOfMonth", "0")]
    [InlineData("DaysOfMonth", "32")]
    [InlineData("At", "7pm")]
    [InlineData("At", "24:00")]
    [InlineData("At", "")]
    [InlineData("Duration", "four hours")]
    public void RejectsInvalidConfig(string field, string value)
    {
        var c = Schedules.Daily("19:00", "4h");
        switch (field)
        {
            case "DaysOfWeek": c.DaysOfWeek = new() { value }; break;
            case "DaysOfMonth": c.DaysOfMonth = new() { int.Parse(value) }; break;
            case "At": c.At = value; break;
            case "Duration": c.Duration = value; break;
        }
        var e = Assert.Throws<FormatException>(() => Parse(c));
        Assert.Contains(field, e.Message);
    }

    [Fact]
    public void DescribesWeekdaysMondayFirst() =>
        Assert.Equal("Mondays, Saturdays and Sundays at 7:00 PM", Parse(Schedules.Weekly("SUN,SAT,MON", "19:00", "4h")).Describe());

    [Fact]
    public void DescribesDaysOfMonth() =>
        Assert.Equal("Days 29, 30 and 31 of the month at 7:00 PM", Parse(Schedules.Monthly("31,29,30", "19:00", "4h")).Describe());

    [Fact]
    public void DescribesOneDayOfMonth() =>
        Assert.Equal("Day 1 of the month at 9:00 AM", Parse(Schedules.Monthly("1", "9:00", "4h")).Describe());

    [Fact]
    public void DescribesEveryDay()
    {
        Assert.Equal("Every day at 12:30 PM", Parse(Schedules.Daily("12:30", "1h")).Describe());
        Assert.Equal("Every day at 12:00 AM", Parse(Schedules.Weekly("MON,TUE,WED,THU,FRI,SAT,SUN", "00:00", "1h")).Describe());
    }

    [Fact]
    public void DescribesBothKindsOfDay() =>
        Assert.Equal("Fridays, and day 13 of the month at 6:00 PM",
            Parse(new SessionScheduleConfig { DaysOfWeek = new() { "FRI" }, DaysOfMonth = new() { 13 }, At = "18:00", Duration = "1h" }).Describe());
}

public class RealmScheduleTests
{
    private static RealmSchedule December() => RealmSchedule.FromConfig(Config(
        "2026-12-01", "2027-01-01",
        Schedules.Weekly("MON,TUE", "19:00", "4h"),
        Schedules.Weekly("SAT", "15:00", "8h"),
        Schedules.Monthly("29,30,31", "19:00", "4h")));

    private static RealmConfig Config(string start, string end, params SessionScheduleConfig[] schedules)
    {
        var c = new RealmConfig
        {
            Name = "December 2026",
            TimeZone = "America/Chicago",
            Start = start,
            End = end,
            Schedules = schedules.ToList(),
        };
        c.Sanitize();
        return c;
    }

    private static DateTime Utc(int month, int day, int hour, int minute = 0, int year = 2026) =>
        new(year, month, day, hour, minute, 0, DateTimeKind.Utc);

    [Fact]
    public void BoundsAreLocalMidnight()
    {
        var s = December();
        Assert.Equal(Utc(12, 1, 6), s.Start);              // CST is UTC-6
        Assert.Equal(Utc(1, 1, 6, year: 2027), s.End);
    }

    [Fact]
    public void ExampleRealmHasFifteenSessions()
    {
        var s = December();
        var windows = s.Windows(Utc(11, 1, 0), Utc(2, 1, 0, year: 2027));
        // Mondays (4) + Tuesdays (5) + Saturdays (4) + the finale on the 30th and 31st; the finale
        // on Tuesday the 29th is the same session as that Tuesday's.
        Assert.Equal(15, windows.Count);
        Assert.Equal(new SessionWindow(Utc(12, 2, 1), Utc(12, 2, 5)), windows[0]);             // Tue Dec 1, 7-11 PM
        Assert.Equal(new SessionWindow(Utc(12, 5, 21), Utc(12, 6, 5)), windows[1]);            // Sat Dec 5, 3-11 PM
        Assert.Equal(new SessionWindow(Utc(1, 1, 1, year: 2027), Utc(1, 1, 5, year: 2027)), windows[^1]); // Thu Dec 31
    }

    [Fact]
    public void SessionsAreCutAtTheEnd()
    {
        var s = RealmSchedule.FromConfig(Config("2026-12-01", "2026-12-31T21:00", Schedules.Daily("19:00", "4h")));
        var last = s.Windows(Utc(12, 31, 0), Utc(1, 2, 0, year: 2027)).Last();
        Assert.Equal(new SessionWindow(Utc(1, 1, 1, year: 2027), Utc(1, 1, 3, year: 2027)), last);
    }

    [Fact]
    public void SessionsStartingBeforeTheStartAreCut()
    {
        var s = RealmSchedule.FromConfig(Config("2026-12-01T20:00", "", Schedules.Daily("19:00", "4h")));
        var first = s.Windows(Utc(11, 25, 0), Utc(12, 3, 0)).First();
        Assert.Equal(new SessionWindow(Utc(12, 2, 2), Utc(12, 2, 5)), first);
    }

    [Fact]
    public void OverlappingSessionsMerge()
    {
        var s = RealmSchedule.FromConfig(Config("", "", Schedules.Weekly("MON", "19:00", "4h"), Schedules.Weekly("MON", "21:00", "4h"), Schedules.Weekly("TUE", "1:00", "1h")));
        var windows = s.Windows(Utc(12, 7, 0), Utc(12, 9, 0));
        // 7 PM-11 PM, 9 PM-1 AM and 1 AM-2 AM: one session, the last joining where the second ends.
        Assert.Equal(new[] { new SessionWindow(Utc(12, 8, 1), Utc(12, 8, 8)) }, windows);
    }

    [Fact]
    public void WindowsIncludeASessionAlreadyRunning()
    {
        var s = December();
        var windows = s.Windows(Utc(12, 2, 3), Utc(12, 2, 4));
        Assert.Equal(new[] { new SessionWindow(Utc(12, 2, 1), Utc(12, 2, 5)) }, windows);
    }

    [Fact]
    public void States()
    {
        var s = December();

        var before = s.StateAt(Utc(11, 20, 0));
        Assert.Equal(RealmPhase.NotStarted, before.Phase);
        Assert.Equal(Utc(12, 2, 1), before.NextOpensAt);

        var during = s.StateAt(Utc(12, 2, 3));
        Assert.True(during.IsOpen);
        Assert.Equal(Utc(12, 2, 5), during.ClosesAt);

        var between = s.StateAt(Utc(12, 2, 5)); // the instant the first session ends
        Assert.Equal(RealmPhase.Resting, between.Phase);
        Assert.Equal(Utc(12, 5, 21), between.NextOpensAt);

        Assert.Equal(RealmPhase.Ended, s.StateAt(Utc(1, 1, 5, year: 2027)).Phase);
        Assert.Equal(RealmPhase.Ended, s.StateAt(Utc(3, 1, 0, year: 2027)).Phase);
    }

    [Fact]
    public void BoundsAloneKeepTheRealmOpenBetweenThem()
    {
        var s = RealmSchedule.FromConfig(Config("2026-12-01", "2027-01-01"));
        Assert.False(s.IsUnrestricted);
        Assert.Equal(RealmPhase.NotStarted, s.StateAt(Utc(11, 30, 0)).Phase);
        var open = s.StateAt(Utc(12, 15, 0));
        Assert.True(open.IsOpen);
        Assert.Equal(Utc(1, 1, 6, year: 2027), open.ClosesAt);
        Assert.Equal(RealmPhase.Ended, s.StateAt(Utc(1, 2, 0, year: 2027)).Phase);
    }

    [Fact]
    public void NoConfigIsAlwaysOpen()
    {
        var c = new RealmConfig();
        c.Sanitize();
        var s = RealmSchedule.FromConfig(c);
        Assert.True(s.IsUnrestricted);
        Assert.True(s.StateAt(DateTime.UtcNow).IsOpen);
        Assert.Empty(s.Windows(DateTime.UtcNow, DateTime.UtcNow.AddDays(1)));
    }

    [Fact]
    public void StartsInADaylightSavingGapAreSkipped()
    {
        // 2:30 AM doesn't exist in Chicago on March 8, 2026.
        var s = RealmSchedule.FromConfig(Config("", "", Schedules.Daily("2:30", "1h")));
        var windows = s.Windows(Utc(3, 7, 0), Utc(3, 9, 12));
        Assert.Equal(new[] { Utc(3, 7, 8, 30), Utc(3, 9, 7, 30) }, windows.Select(w => w.Start));
    }

    [Fact]
    public void ExactInstantBounds()
    {
        var s = RealmSchedule.FromConfig(Config("2026-12-01T19:00:00Z", "2026-12-02T00:00:00+02:00"));
        Assert.Equal(Utc(12, 1, 19), s.Start);
        Assert.Equal(Utc(12, 1, 22), s.End);
    }

    [Theory]
    [InlineData("Start", "December 1st")]
    [InlineData("End", "2026-13-01")]
    [InlineData("TimeZone", "Middle/Earth")]
    [InlineData("At", "19")]
    [InlineData("Duration", "4 hours")]
    [InlineData("Duration", "0h")]
    [InlineData("Duration", "")]
    public void InvalidConfigSaysWhere(string field, string value)
    {
        var c = Config("2026-12-01", "2027-01-01", Schedules.Daily("19:00", "4h"));
        switch (field)
        {
            case "Start": c.Start = value; break;
            case "End": c.End = value; break;
            case "TimeZone": c.TimeZone = value; break;
            case "At": c.Schedules[0].At = value; break;
            case "Duration": c.Schedules[0].Duration = value; break;
        }
        var e = Assert.Throws<FormatException>(() => RealmSchedule.FromConfig(c));
        Assert.Contains(field is "At" or "Duration" ? "Schedules[0]" : field, e.Message);
    }

    [Fact]
    public void EndMustFollowStart() =>
        Assert.Throws<FormatException>(() => RealmSchedule.FromConfig(Config("2027-01-01", "2026-12-01")));

    [Theory]
    [InlineData("4h", 240)]
    [InlineData("90m", 90)]
    [InlineData("1h30m", 90)]
    [InlineData("1h 30m", 90)]
    [InlineData("2d", 2880)]
    [InlineData("8H", 480)]
    public void ParsesDurations(string s, int minutes) => Assert.Equal(TimeSpan.FromMinutes(minutes), RealmSchedule.ParseDuration(s));

    [Fact]
    public void FormatsLocalTimes() =>
        Assert.Equal("Tuesday, December 1 at 7:00 PM", December().FormatLocal(Utc(12, 2, 1)));

    [Fact]
    public void WarningsDefaultAndSort()
    {
        var c = new RealmConfig();
        c.Sanitize();
        Assert.Equal(new[] { 60, 15, 5, 1 }, c.WarnMinutesBefore);

        c.WarnMinutesBefore = new() { 1, 30, 0, 30 };
        c.Sanitize();
        Assert.Equal(new[] { 30, 1 }, c.WarnMinutesBefore);
    }

    // Exile. December()'s first sessions, in UTC: Tue Dec 1 7-11 PM CST is Dec 2 01:00-05:00, and
    // Sat Dec 5 3-11 PM CST is Dec 5 21:00 to Dec 6 05:00.

    [Fact]
    public void ExileCarriesOverIntoTheNextSession()
    {
        // Died 30 minutes before the session ended, exiled for an hour: back 30 minutes into the next one.
        Assert.Equal(Utc(12, 5, 21, 30), December().ExileEndsAt(Utc(12, 2, 4, 30), TimeSpan.FromHours(1)));
    }

    [Fact]
    public void ExileWithinOneSession() =>
        Assert.Equal(Utc(12, 2, 3), December().ExileEndsAt(Utc(12, 2, 2), TimeSpan.FromHours(1)));

    [Fact]
    public void ExileFromADeathOutsideASessionStartsAtTheNext() =>
        Assert.Equal(Utc(12, 5, 22), December().ExileEndsAt(Utc(12, 3, 12), TimeSpan.FromHours(1)));

    [Fact]
    public void ExileSpanningSeveralSessions()
    {
        // 4 hours of Tuesday's session, then the other 6 of Saturday's.
        Assert.Equal(Utc(12, 6, 3), December().ExileEndsAt(Utc(12, 2, 1), TimeSpan.FromHours(10)));
    }

    [Fact]
    public void ExileOutlastingTheRealmNeverEnds() =>
        Assert.Null(December().ExileEndsAt(Utc(1, 1, 1, year: 2027), TimeSpan.FromHours(10)));

    [Fact]
    public void ExileWithoutAScheduleIsRealTime()
    {
        var c = new RealmConfig();
        c.Sanitize();
        var s = RealmSchedule.FromConfig(c);
        Assert.Equal(Utc(12, 10, 13), s.ExileEndsAt(Utc(12, 10, 12), TimeSpan.FromHours(1)));
    }

    [Fact]
    public void ExileWithBoundsOnly()
    {
        var s = RealmSchedule.FromConfig(Config("2026-12-01", "2027-01-01"));
        Assert.Equal(Utc(12, 15, 13), s.ExileEndsAt(Utc(12, 15, 12), TimeSpan.FromHours(1)));
        Assert.Null(s.ExileEndsAt(Utc(1, 1, 5, 30, year: 2027), TimeSpan.FromHours(1))); // 30 minutes before the end
    }

    [Fact]
    public void ExileDurationConfig()
    {
        var c = Config("2026-12-01", "2027-01-01");
        Assert.Null(RealmSchedule.FromConfig(c).Exile);
        c.ExileDuration = "1h30m";
        Assert.Equal(TimeSpan.FromMinutes(90), RealmSchedule.FromConfig(c).Exile);
        c.ExileDuration = "a while";
        Assert.Contains("ExileDuration", Assert.Throws<FormatException>(() => RealmSchedule.FromConfig(c)).Message);
    }
}
