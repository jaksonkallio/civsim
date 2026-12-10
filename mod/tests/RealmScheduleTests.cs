using CivSim.Sessions;
using Xunit;

namespace CivSim.Tests;

public class CronExpressionTests
{
    [Theory]
    [InlineData("0 19 * *")]
    [InlineData("0 19 * * * *")]
    [InlineData("60 19 * * *")]
    [InlineData("0 24 * * *")]
    [InlineData("0 19 0 * *")]
    [InlineData("0 19 * 13 *")]
    [InlineData("0 19 * * 8")]
    [InlineData("0 19 * * FUNDAY")]
    [InlineData("0 19-17 * * *")]
    [InlineData("*/0 * * * *")]
    [InlineData("")]
    public void RejectsInvalidExpressions(string expr) => Assert.Throws<FormatException>(() => CronExpression.Parse(expr));

    [Fact]
    public void WeekdaysByName()
    {
        var c = CronExpression.Parse("0 19 * * MON,TUE");
        Assert.True(c.MatchesDate(new DateOnly(2026, 12, 7)));  // Monday
        Assert.True(c.MatchesDate(new DateOnly(2026, 12, 8)));  // Tuesday
        Assert.False(c.MatchesDate(new DateOnly(2026, 12, 9))); // Wednesday
        Assert.Equal(new[] { new TimeOnly(19, 0) }, c.TimesOfDay());
    }

    [Fact]
    public void SundayIsZeroOrSeven()
    {
        var sunday = new DateOnly(2026, 12, 6);
        Assert.True(CronExpression.Parse("0 0 * * 0").MatchesDate(sunday));
        Assert.True(CronExpression.Parse("0 0 * * 7").MatchesDate(sunday));
        Assert.True(CronExpression.Parse("0 0 * * 5-7").MatchesDate(sunday));
    }

    [Fact]
    public void RestrictedDayOfMonthAndWeekdayMatchEither()
    {
        var c = CronExpression.Parse("0 0 13 * FRI");
        Assert.True(c.MatchesDate(new DateOnly(2026, 12, 13)));  // a Sunday, but the 13th
        Assert.True(c.MatchesDate(new DateOnly(2026, 12, 4)));   // a Friday
        Assert.False(c.MatchesDate(new DateOnly(2026, 12, 5)));
    }

    [Fact]
    public void StarredFieldDoesNotRestrictTheDay()
    {
        // "*/2" in the day of week still counts as unrestricted, as in classic cron.
        var c = CronExpression.Parse("0 0 1 * */2");
        Assert.True(c.MatchesDate(new DateOnly(2026, 12, 1)));
        Assert.False(c.MatchesDate(new DateOnly(2026, 12, 6))); // a Sunday, but not the 1st
    }

    [Fact]
    public void RangesStepsAndMonths()
    {
        var c = CronExpression.Parse("0,30 18-22/2 29-31 DEC *");
        Assert.Equal(new[] { 18, 20, 22 }, c.TimesOfDay().Select(t => t.Hour).Distinct());
        Assert.Equal(6, c.TimesOfDay().Count());
        Assert.True(c.MatchesDate(new DateOnly(2026, 12, 30)));
        Assert.False(c.MatchesDate(new DateOnly(2026, 11, 30)));
        Assert.False(c.MatchesDate(new DateOnly(2026, 12, 28)));
    }

    [Theory]
    [InlineData("0 19 * * MON,TUE", "Mondays and Tuesdays at 7:00 PM")]
    [InlineData("0 15 * * SAT", "Saturdays at 3:00 PM")]
    [InlineData("0 19 29-31 * *", "Days 29, 30 and 31 of the month at 7:00 PM")]
    [InlineData("30 12 * * *", "Every day at 12:30 PM")]
    [InlineData("0 9,21 1 * *", "Day 1 of the month at 9:00 AM and 9:00 PM")]
    [InlineData("0 18 * DEC FRI", "Fridays at 6:00 PM in December")]
    [InlineData("0 0 13 * FRI", "Fridays, and day 13 of the month at 12:00 AM")]
    [InlineData("*/5 * * * *", "*/5 * * * *")]
    public void Describes(string expr, string text) => Assert.Equal(text, CronExpression.Parse(expr).Describe());
}

public class RealmScheduleTests
{
    private static RealmSchedule December() => RealmSchedule.FromConfig(Config(
        "2026-12-01", "2027-01-01",
        ("0 19 * * MON,TUE", "4h"),
        ("0 15 * * SAT", "8h"),
        ("0 19 29-31 * *", "4h")));

    private static RealmConfig Config(string start, string end, params (string Cron, string Duration)[] schedules)
    {
        var c = new RealmConfig
        {
            Name = "December 2026",
            TimeZone = "America/Chicago",
            Start = start,
            End = end,
            Schedules = schedules.Select(s => new SessionScheduleConfig { Cron = s.Cron, Duration = s.Duration }).ToList(),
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
        var s = RealmSchedule.FromConfig(Config("2026-12-01", "2026-12-31T21:00", ("0 19 * * *", "4h")));
        var last = s.Windows(Utc(12, 31, 0), Utc(1, 2, 0, year: 2027)).Last();
        Assert.Equal(new SessionWindow(Utc(1, 1, 1, year: 2027), Utc(1, 1, 3, year: 2027)), last);
    }

    [Fact]
    public void SessionsStartingBeforeTheStartAreCut()
    {
        var s = RealmSchedule.FromConfig(Config("2026-12-01T20:00", "", ("0 19 * * *", "4h")));
        var first = s.Windows(Utc(11, 25, 0), Utc(12, 3, 0)).First();
        Assert.Equal(new SessionWindow(Utc(12, 2, 2), Utc(12, 2, 5)), first);
    }

    [Fact]
    public void OverlappingSessionsMerge()
    {
        var s = RealmSchedule.FromConfig(Config("", "", ("0 19 * * MON", "4h"), ("0 21 * * MON", "4h"), ("0 1 * * TUE", "1h")));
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
    public void ScheduleThatNeverRunsAgainHasEnded()
    {
        // February 30th never comes.
        var s = RealmSchedule.FromConfig(Config("", "", ("0 19 30 FEB *", "1h")));
        Assert.Equal(RealmPhase.Ended, s.StateAt(Utc(12, 1, 0)).Phase);
    }

    [Fact]
    public void StartsInADaylightSavingGapAreSkipped()
    {
        // 2:30 AM doesn't exist in Chicago on March 8, 2026.
        var s = RealmSchedule.FromConfig(Config("", "", ("30 2 * * *", "1h")));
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
    [InlineData("Cron", "0 19 * *")]
    [InlineData("Duration", "4 hours")]
    [InlineData("Duration", "0h")]
    [InlineData("Duration", "")]
    public void InvalidConfigSaysWhere(string field, string value)
    {
        var c = Config("2026-12-01", "2027-01-01", ("0 19 * * *", "4h"));
        switch (field)
        {
            case "Start": c.Start = value; break;
            case "End": c.End = value; break;
            case "TimeZone": c.TimeZone = value; break;
            case "Cron": c.Schedules[0].Cron = value; break;
            case "Duration": c.Schedules[0].Duration = value; break;
        }
        var e = Assert.Throws<FormatException>(() => RealmSchedule.FromConfig(c));
        Assert.Contains(field is "Cron" or "Duration" ? "Schedules[0]" : field, e.Message);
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
        Assert.Equal(new[] { 15, 5, 1 }, c.WarnMinutesBefore);

        c.WarnMinutesBefore = new() { 1, 30, 0, 30 };
        c.Sanitize();
        Assert.Equal(new[] { 30, 1 }, c.WarnMinutesBefore);
    }
}
