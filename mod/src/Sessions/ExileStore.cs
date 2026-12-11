using System.Text.Json;
using Vintagestory.API.Server;

namespace Realmkeeper.Sessions;

/// <summary>
/// When each exiled player died. Only the death is kept: when they may return is worked out from
/// it and the schedule (<see cref="RealmSchedule.ExileEndsAt"/>), so it follows any change to the
/// schedule or the exile's length. Kept in the world save, so exiles survive restarts and a new
/// world starts without any.
/// </summary>
public sealed class ExileStore
{
    private const string SaveKey = "realmkeeper:exiles";

    private readonly ICoreServerAPI _api;
    /// <summary>Time of death (UTC) by player uid.</summary>
    private Dictionary<string, DateTime> _deaths = new();

    public ExileStore(ICoreServerAPI api) => _api = api;

    public void Load()
    {
        var bytes = _api.WorldManager.SaveGame.GetData(SaveKey);
        if (bytes == null || bytes.Length == 0) return;
        try
        {
            _deaths = JsonSerializer.Deserialize<Dictionary<string, DateTime>>(bytes) ?? new();
        }
        catch (JsonException e)
        {
            _api.Logger.Error("[realmkeeper] Exiles in the save are unreadable; starting fresh: {0}", e.Message);
        }
    }

    public IReadOnlyDictionary<string, DateTime> All => _deaths;

    public DateTime? DiedAt(string playerUid) => _deaths.TryGetValue(playerUid, out var at) ? at : null;

    public void Exile(string playerUid, DateTime diedAt)
    {
        _deaths[playerUid] = diedAt;
        Save();
    }

    /// <summary>Ends a player's exile; false if they weren't exiled.</summary>
    public bool Release(string playerUid)
    {
        if (!_deaths.Remove(playerUid)) return false;
        Save();
        return true;
    }

    private void Save() => _api.WorldManager.SaveGame.StoreData(SaveKey, JsonSerializer.SerializeToUtf8Bytes(_deaths));
}
