# Boots a VM running services.civsim-web with a local Postgres, sends it a batch the way the mod
# would, and checks the site and the Chronicle show it.
self:

let
  world = "nixos-test-world";
  event =
    id: type: player: data:
    {
      inherit id type data;
      occurred_at = "2026-12-10T12:00:00Z";
      position = {
        x = 512000;
        y = 120;
        z = 512000;
        dimension = 0;
      };
    }
    // (if player == null then { } else { inherit player; });
  alice = {
    uid = "aliceUID";
    name = "Alice";
  };
  batch = builtins.toJSON {
    schema_version = 1;
    server_id = "test-server";
    world_id = world;
    mod_version = "0.1.0";
    sent_at = "2026-12-10T12:00:05Z";
    events = [
      (event "e1" "server_start" null {
        game_version = "1.22.7";
        world_name = "Nix Test World";
        default_spawn = {
          x = 512000;
          y = 120;
          z = 512000;
          dimension = 0;
        };
      })
      (event "e2" "player_first_join" alice { })
      (event "e3" "player_join" alice { role = "suplayer"; })
      (event "e4" "player_snapshot" alice {
        game_mode = "Survival";
        health = 15;
        max_health = 15;
        saturation = 1200;
      })
    ];
  };
in
{
  name = "civsim-web";

  nodes.machine = {
    imports = [ self.nixosModules.default ];
    services.civsim-web = {
      enable = true;
      publicUrl = "http://localhost:8080";
      # Root-only, like a real secret: the service reads it as a systemd credential.
      webhooksFile = "/etc/civsim/webhooks.json";
    };
    environment.etc."civsim/webhooks.json" = {
      mode = "0400";
      text = builtins.toJSON {
        webhooks = [
          {
            name = "test";
            format = "json";
            url = "http://127.0.0.1:9/unused";
          }
        ];
      };
    };
  };

  testScript = ''
    machine.wait_for_unit("civsim-web.service")
    machine.wait_until_succeeds("curl -sf http://127.0.0.1:8080/healthz")

    # The webhooks file loaded through the credential, though the service can't read /etc/civsim.
    machine.succeed("journalctl -u civsim-web.service | grep -q 'mirroring the chronicle to webhooks'")

    result = machine.succeed("""curl -sf http://127.0.0.1:8080/api/v1/events \
      -H 'Content-Type: application/json' --data-binary @- <<'EOF'
    ${batch}
    EOF""")
    assert '"stored":4' in result, result

    machine.succeed("curl -sf http://127.0.0.1:8080/worlds/${world}/players | grep -q Alice")
    machine.succeed("curl -sf http://127.0.0.1:8080/worlds/${world}/players | grep -q 'Nix Test World'")
    # The projector writes Chronicle entries on its own goroutine, within a few seconds.
    machine.wait_until_succeeds("curl -sf http://127.0.0.1:8080/worlds/${world}/chronicle | grep -q 'Here begins the Chronicle of Nix Test World'")
    machine.wait_until_succeeds("curl -sf http://127.0.0.1:8080/worlds/${world}/chronicle | grep -q 'players/Alice'")

    # Stats survive a restart: they're in Postgres, not memory.
    machine.systemctl("restart civsim-web.service")
    machine.wait_until_succeeds("curl -sf http://127.0.0.1:8080/worlds/${world}/players | grep -q Alice")
  '';
}
