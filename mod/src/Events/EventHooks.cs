using System.Text.Json;
using CivSim.Factions;
using CivSim.Sessions;
using CivSim.Transport;
using Vintagestory.API.Common;
using Vintagestory.API.Common.Entities;
using Vintagestory.API.Config;
using Vintagestory.API.Datastructures;
using Vintagestory.API.Server;

namespace CivSim.Events;

/// <summary>
/// Subscribes to server-side game events and turns them into <see cref="GameEvent"/>s.
/// All handlers run on the game thread, so they only build a small object and enqueue it;
/// every handler is wrapped so a bug here can never break gameplay.
/// </summary>
public sealed class EventHooks
{
    private readonly ICoreServerAPI _api;
    private readonly CivSimConfig _config;
    private readonly EventSink _sink;
    private readonly HashSet<string> _disabled;
    private readonly FactionStyleStore _styles;
    private readonly SessionGate _gate;

    /// <summary>
    /// Players created while the realm was closed, whose player_first_join waits for their first
    /// admitted join: the game only creates a player once, and a player turned away at the door
    /// hasn't arrived yet. Kept in the world save so it survives restarts.
    /// </summary>
    private HashSet<string> _pendingArrivals = new();
    private const string PendingArrivalsKey = "civsim:pending-arrivals";

    /// <summary>Player UID -> when their current session started (real time).</summary>
    private readonly Dictionary<string, DateTime> _sessionStart = new();

    public EventHooks(ICoreServerAPI api, CivSimConfig config, EventSink sink, FactionStyleStore styles, SessionGate gate)
    {
        _api = api;
        _config = config;
        _sink = sink;
        _disabled = new HashSet<string>(config.DisabledEvents, StringComparer.OrdinalIgnoreCase);
        _styles = styles;
        _gate = gate;
    }

    public void Register()
    {
        var ev = _api.Event;

        ev.ServerRunPhase(EnumServerRunPhase.RunGame, () => Guard(EventTypes.ServerStart, OnServerStart));
        ev.ServerRunPhase(EnumServerRunPhase.Shutdown, () => Guard(EventTypes.ServerStop, OnServerStop));

        ev.PlayerCreate += p => Guard(EventTypes.PlayerFirstJoin, () => OnPlayerCreate(p));
        ev.PlayerJoin += p => Guard(EventTypes.PlayerJoin, () => OnPlayerJoin(p));
        ev.PlayerDisconnect += p => Guard(EventTypes.PlayerLeave, () => OnPlayerLeave(p));
        ev.PlayerRespawn += p => Guard(EventTypes.PlayerRespawn, () => Emit(EventTypes.PlayerRespawn, p));
        ev.PlayerDeath += (p, dmg) => Guard(EventTypes.PlayerDeath, () => OnPlayerDeath(p, dmg));
        ev.OnEntityDeath += (e, dmg) => Guard(EventTypes.CreatureKilled, () => OnEntityDeath(e, dmg));
        ev.DidPlaceBlock += (p, oldId, sel, stack) => Guard(EventTypes.BlockPlaced, () => OnBlockPlaced(p, oldId, sel, stack));
        ev.DidBreakBlock += (p, oldId, sel) => Guard(EventTypes.BlockBroken, () => OnBlockBroken(p, oldId, sel));
        ev.PlayerChat += OnPlayerChat;

        if (_config.PlayerSnapshotIntervalSeconds > 0)
        {
            ev.RegisterGameTickListener(_ => Guard(EventTypes.PlayerSnapshot, OnSnapshotTick), _config.PlayerSnapshotIntervalSeconds * 1000);
        }
    }

    // ---- Handlers ---------------------------------------------------------------------------

    private void OnServerStart()
    {
        Emit(EventTypes.ServerStart, data: new()
        {
            ["game_version"] = GameVersion.ShortGameVersion,
            ["world_name"] = _api.WorldManager.SaveGame?.WorldName,
            ["seed"] = _api.World.Seed,
            ["map_size"] = new[] { _api.WorldManager.MapSizeX, _api.WorldManager.MapSizeY, _api.WorldManager.MapSizeZ },
            ["default_spawn"] = Position.From(_api.World.DefaultSpawnPosition?.AsBlockPos),
        });
    }

    private void OnServerStop()
    {
        // Close out sessions for anyone still online so playtime stays accurate.
        foreach (var player in _api.World.AllOnlinePlayers)
        {
            if (player is IServerPlayer sp) OnPlayerLeave(sp, reason: "server_stop");
        }
        Emit(EventTypes.ServerStop);
    }

    public void LoadSaveData()
    {
        var bytes = _api.WorldManager.SaveGame.GetData(PendingArrivalsKey);
        if (bytes == null || bytes.Length == 0) return;
        try
        {
            _pendingArrivals = JsonSerializer.Deserialize<HashSet<string>>(bytes) ?? new();
        }
        catch (JsonException e)
        {
            _api.Logger.Error("[civsim] Pending arrivals in the save are unreadable; starting fresh: {0}", e.Message);
        }
    }

    private void SavePendingArrivals() =>
        _api.WorldManager.SaveGame.StoreData(PendingArrivalsKey, JsonSerializer.SerializeToUtf8Bytes(_pendingArrivals));

    private void OnPlayerCreate(IServerPlayer player)
    {
        if (_gate.Admits(player))
        {
            Emit(EventTypes.PlayerFirstJoin, player);
            return;
        }
        if (_pendingArrivals.Add(player.PlayerUID)) SavePendingArrivals();
    }

    private void OnPlayerJoin(IServerPlayer player)
    {
        // Turned away by the session gate: they were never really here.
        if (!_gate.Admits(player)) return;

        if (_pendingArrivals.Remove(player.PlayerUID))
        {
            SavePendingArrivals();
            Emit(EventTypes.PlayerFirstJoin, player);
        }
        _sessionStart[player.PlayerUID] = DateTime.UtcNow;
        Emit(EventTypes.PlayerJoin, player, data: new()
        {
            // No game_mode here: a brand-new player is still in character creation (Spectator) when
            // PlayerJoin fires. player_snapshot carries the real mode.
            ["role"] = player.Role?.Code,
        });
    }

    // "session_end" when the session gate sent them away as a session ended.
    private void OnPlayerLeave(IServerPlayer player) =>
        OnPlayerLeave(player, reason: _gate.TakeSentAwayReason(player.PlayerUID) ?? "disconnect");

    private void OnPlayerLeave(IServerPlayer player, string reason)
    {
        // No open session means we already closed it (e.g. on server_stop); avoid a duplicate.
        if (!_sessionStart.Remove(player.PlayerUID, out var start)) return;

        var sessionSeconds = Math.Round((DateTime.UtcNow - start).TotalSeconds, 1);
        Emit(EventTypes.PlayerLeave, player, data: new()
        {
            ["reason"] = reason,
            ["session_seconds"] = sessionSeconds,
        });
    }

    private void OnPlayerDeath(IServerPlayer player, DamageSource? dmg)
    {
        var data = DescribeDamage(dmg);
        var killer = Killer(dmg);
        data["pvp"] = killer is EntityPlayer killerPlayer && killerPlayer.PlayerUID != player.PlayerUID;
        Emit(EventTypes.PlayerDeath, player, data: data);
    }

    /// <summary>Non-player entity killed by a player. Player victims are covered by player_death.</summary>
    private void OnEntityDeath(Entity entity, DamageSource? dmg)
    {
        if (entity is EntityPlayer) return;
        if (Killer(dmg) is not EntityPlayer killer || killer.Player == null) return;

        var data = DescribeDamage(dmg);
        data["entity_code"] = entity.Code?.ToString();
        data["entity_id"] = entity.EntityId;
        Emit(EventTypes.CreatureKilled, killer.Player, Position.From(entity), data);
    }

    private void OnBlockPlaced(IServerPlayer player, int oldBlockId, BlockSelection sel, ItemStack? withStack)
    {
        var placed = _api.World.BlockAccessor.GetBlock(sel.Position);
        // Fall back to the held block if the position no longer reflects the placed block.
        var code = placed?.BlockId is > 0 ? placed.Code : withStack?.Block?.Code;
        Emit(EventTypes.BlockPlaced, player, Position.From(sel.Position), new()
        {
            ["block_code"] = code?.ToString(),
            ["replaced_block_code"] = oldBlockId > 0 ? _api.World.GetBlock(oldBlockId)?.Code?.ToString() : null,
        });
    }

    private void OnBlockBroken(IServerPlayer player, int oldBlockId, BlockSelection sel)
    {
        Emit(EventTypes.BlockBroken, player, Position.From(sel.Position), new()
        {
            ["block_code"] = _api.World.GetBlock(oldBlockId)?.Code?.ToString(),
            // Whatever was in hand (may be a block or nothing), not necessarily a tool.
            ["held_item_code"] =player.InventoryManager?.ActiveHotbarSlot?.Itemstack?.Collectible?.Code?.ToString(),
        });
    }

    // Has ref params, so it can't be a lambda subscription like the others.
    private void OnPlayerChat(IServerPlayer player, int channelId, ref string message, ref string data, BoolRef consumed)
    {
        var text = StripChatPrefix(message);
        Guard(EventTypes.ChatMessage, () =>
        {
            var payload = new Dictionary<string, object?>
            {
                ["channel_id"] = channelId,
                ["length"] = text?.Length ?? 0,
            };
            if (_config.IncludeChatContent) payload["message"] = text;
            Emit(EventTypes.ChatMessage, player, data: payload);
        });
    }

    private void OnSnapshotTick()
    {
        foreach (var player in _api.World.AllOnlinePlayers)
        {
            if (player is not IServerPlayer sp || sp.Entity == null) continue;
            // A player being turned away can linger for a moment; don't count them as here.
            if (!_gate.Admits(sp)) continue;

            var health = sp.Entity.WatchedAttributes.GetTreeAttribute("health");
            var hunger = sp.Entity.WatchedAttributes.GetTreeAttribute("hunger");
            Emit(EventTypes.PlayerSnapshot, sp, data: new()
            {
                ["game_mode"] = sp.WorldData?.CurrentGameMode.ToString(),
                ["health"] = health?.GetFloat("currenthealth"),
                ["max_health"] = health?.GetFloat("maxhealth"),
                ["saturation"] = hunger?.GetFloat("currentsaturation"),
                ["groups"] = DescribeGroups(sp),
            });
        }
    }

    /// <summary>
    /// The player's current group memberships. Sent with every snapshot rather than tracked
    /// through join/leave events: the backend just mirrors the latest list, so a missed event
    /// can't leave it wrong.
    /// </summary>
    private List<object> DescribeGroups(IServerPlayer player)
    {
        var groups = new List<object>();
        foreach (var m in player.Groups ?? Array.Empty<PlayerGroupMembership>())
        {
            if (m == null || m.Level == EnumPlayerGroupMemberShip.None) continue;
            // The membership's own name is a cached copy; the registry has the current one.
            var name = _api.Groups.PlayerGroupsById.TryGetValue(m.GroupUid, out var g) && g != null ? g.Name : m.GroupName;
            // Heraldry rides along with membership so the site mirrors it like the name: no separate
            // event to miss. Unset fields are null and left out of the JSON.
            var style = _styles.Get(m.GroupUid);
            groups.Add(new
            {
                uid = m.GroupUid,
                name,
                level = m.Level.ToString().ToLowerInvariant(),
                primary_color = style?.Primary,
                secondary_color = style?.Secondary,
                crest = style?.Crest,
                motto = style?.Motto,
            });
        }
        return groups;
    }

    // ---- Helpers ----------------------------------------------------------------------------

    private void Emit(string type, IPlayer? player = null, Position? position = null, Dictionary<string, object?>? data = null)
    {
        if (_disabled.Contains(type)) return;

        _sink.Enqueue(new GameEvent
        {
            Type = type,
            GameTime = GameTime.From(_api.World),
            Player = PlayerRef.From(player),
            Position = position ?? Position.From(player?.Entity),
            Data = data ?? new(),
        });
    }

    private void Guard(string type, Action action)
    {
        if (_disabled.Contains(type)) return;
        try
        {
            action();
        }
        catch (Exception e)
        {
            _api.Logger.Error("[civsim] Failed to record {0} event: {1}", type, e);
        }
    }

    /// <summary>
    /// By the time PlayerChat fires the server has already formatted the line for display as
    /// "&lt;strong&gt;Name:&lt;/strong&gt; text"; keep only what the player typed.
    /// </summary>
    private static string? StripChatPrefix(string? message)
    {
        const string open = "<strong>", close = "</strong>";
        if (message == null || !message.StartsWith(open, StringComparison.Ordinal)) return message;
        var end = message.IndexOf(close, StringComparison.Ordinal);
        return end < 0 ? message : message[(end + close.Length)..].TrimStart();
    }

    /// <summary>The entity ultimately responsible (e.g. the archer, not the arrow).</summary>
    private static Entity? Killer(DamageSource? dmg) => dmg?.CauseEntity ?? dmg?.SourceEntity;

    private static Dictionary<string, object?> DescribeDamage(DamageSource? dmg)
    {
        var data = new Dictionary<string, object?>();
        if (dmg == null) return data;

        data["damage_source"] = dmg.Source.ToString();
        data["damage_type"] = dmg.Type.ToString();

        var killer = Killer(dmg);
        if (killer != null)
        {
            data["killer_entity_code"] = killer.Code?.ToString();
            if (killer is EntityPlayer ep && ep.Player != null)
            {
                data["killer_player"] = PlayerRef.From(ep.Player);
            }
        }

        // Weapon/projectile, when it differs from the killer (arrows, spears, falling blocks...).
        if (dmg.SourceEntity != null && dmg.SourceEntity != killer)
        {
            data["source_entity_code"] = dmg.SourceEntity.Code?.ToString();
        }
        return data;
    }
}

public static class EventTypes
{
    public const string ServerStart = "server_start";
    public const string ServerStop = "server_stop";
    public const string PlayerFirstJoin = "player_first_join";
    public const string PlayerJoin = "player_join";
    public const string PlayerLeave = "player_leave";
    public const string PlayerRespawn = "player_respawn";
    public const string PlayerDeath = "player_death";
    public const string CreatureKilled = "creature_killed";
    public const string BlockPlaced = "block_placed";
    public const string BlockBroken = "block_broken";
    public const string ChatMessage = "chat_message";
    public const string PlayerSnapshot = "player_snapshot";
    public const string RealmSchedule = "realm_schedule";
}
