using System.Text.Json;
using Vintagestory.API.Server;

namespace Realmkeeper.Factions;

/// <summary>A faction's chosen heraldry. Values are heraldry.json names (and free text for Motto).</summary>
public sealed class FactionStyle
{
    public string? Primary { get; set; }
    public string? Secondary { get; set; }
    public string? Crest { get; set; }
    public string? Motto { get; set; }

    public bool IsEmpty => Primary == null && Secondary == null && Crest == null && Motto == null;
}

/// <summary>
/// Faction heraldry, kept in the world save so it belongs to the world (a reset starts fresh) and
/// survives restarts. It reaches the stats site through every player_snapshot, so a missed batch
/// heals itself within one snapshot interval.
/// </summary>
public sealed class FactionStyleStore
{
    private const string SaveKey = "realmkeeper:factions";

    private sealed class Data
    {
        /// <summary>Heraldry by group uid.</summary>
        public Dictionary<int, FactionStyle> Styles { get; set; } = new();

        /// <summary>For leaders of several factions: which one their commands apply to, by player uid.</summary>
        public Dictionary<string, int> Chosen { get; set; } = new();
    }

    private readonly ICoreServerAPI _api;
    private Data _data = new();

    public FactionStyleStore(ICoreServerAPI api) => _api = api;

    public void Load()
    {
        var bytes = _api.WorldManager.SaveGame.GetData(SaveKey);
        if (bytes == null || bytes.Length == 0) return;
        try
        {
            _data = JsonSerializer.Deserialize<Data>(bytes) ?? new Data();
        }
        catch (JsonException e)
        {
            _api.Logger.Error("[realmkeeper] Faction heraldry in the save is unreadable; starting fresh: {0}", e.Message);
            _data = new Data();
        }
    }

    public FactionStyle? Get(int groupUid) => _data.Styles.TryGetValue(groupUid, out var s) ? s : null;

    public void Update(int groupUid, Action<FactionStyle> change)
    {
        var style = Get(groupUid) ?? new FactionStyle();
        change(style);
        if (style.IsEmpty) _data.Styles.Remove(groupUid);
        else _data.Styles[groupUid] = style;
        Save();
    }

    public int? GetChosen(string playerUid) => _data.Chosen.TryGetValue(playerUid, out var g) ? g : null;

    public void SetChosen(string playerUid, int groupUid)
    {
        _data.Chosen[playerUid] = groupUid;
        Save();
    }

    private void Save() => _api.WorldManager.SaveGame.StoreData(SaveKey, JsonSerializer.SerializeToUtf8Bytes(_data));
}
