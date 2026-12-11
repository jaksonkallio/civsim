using Vintagestory.API.Common;
using Vintagestory.API.Common.Entities;
using Vintagestory.API.MathTools;

namespace Realmkeeper.Events;

/// <summary>
/// A single in-game occurrence. Serialized with snake_case property names; see mod/README.md
/// for the wire format. Keys inside <see cref="Data"/> are written as-is (already snake_case).
/// </summary>
public sealed class GameEvent
{
    /// <summary>Unique per event so the backend can de-duplicate retried batches.</summary>
    public string Id { get; init; } = Guid.NewGuid().ToString("N");
    public required string Type { get; init; }
    public DateTime OccurredAt { get; init; } = DateTime.UtcNow;
    public GameTime? GameTime { get; init; }
    public PlayerRef? Player { get; init; }
    public Position? Position { get; init; }
    public Dictionary<string, object?> Data { get; init; } = new();
}

public sealed record PlayerRef(string Uid, string Name)
{
    public static PlayerRef? From(IPlayer? player) =>
        player == null ? null : new PlayerRef(player.PlayerUID, player.PlayerName);
}

/// <summary>Absolute world coordinates (not the spawn-relative ones shown in-game).</summary>
public sealed record Position(double X, double Y, double Z, int Dimension)
{
    public static Position? From(BlockPos? pos) =>
        pos == null ? null : new Position(pos.X, pos.Y, pos.Z, pos.dimension);

    public static Position? From(Entity? entity)
    {
        var p = entity?.Pos;
        if (p == null) return null;
        return new Position(Math.Round(p.X, 2), Math.Round(p.Y, 2), Math.Round(p.Z, 2), p.Dimension);
    }
}

public sealed record GameTime(double TotalDays, int Year, int Month, int DayOfYear, float HourOfDay)
{
    public static GameTime? From(IWorldAccessor world)
    {
        var cal = world.Calendar;
        if (cal == null) return null;
        return new GameTime(Math.Round(cal.TotalDays, 4), cal.Year, cal.Month, cal.DayOfYear, (float)Math.Round(cal.HourOfDay, 2));
    }
}
