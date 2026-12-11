# Boots a VM running services.realmkeeper-web with a local Postgres, sends it a batch the way the mod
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
  name = "realmkeeper-web";

  nodes.machine = {
    imports = [ self.nixosModules.default ];
    services.realmkeeper-web = {
      enable = true;
      publicUrl = "http://localhost:8080";
      # Root-only, like a real secret: the service reads it as a systemd credential.
      webhooksFile = "/etc/realmkeeper/webhooks.json";
    };
    environment.etc."realmkeeper/webhooks.json" = {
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
    import time

    base = "http://127.0.0.1:8080"

    # Pages are fetched whole and matched here rather than piped into `grep -q`, which races: grep exits at its first match, curl is then writing into a closed pipe and fails with exit 23, and the driver's `pipefail` fails the step -- or not, depending on page size and timing.
    def page(path):
        return machine.succeed(f"curl -sf {base}{path}")

    # For what appears asynchronously: Chronicle entries (the projector runs on its own goroutine) and anything after a restart.
    def wait_for(path, text, timeout=60):
        deadline = time.monotonic() + timeout
        while True:
            status, out = machine.execute(f"curl -sf {base}{path}")
            if status == 0 and text in out:
                return
            assert time.monotonic() < deadline, f"{path} never showed {text!r}"
            time.sleep(1)

    machine.wait_for_unit("realmkeeper-web.service")
    machine.wait_until_succeeds(f"curl -sf {base}/healthz")

    # The webhooks file loaded through the credential, though the service can't read /etc/realmkeeper.
    journal = machine.succeed("journalctl -u realmkeeper-web.service")
    assert "mirroring the chronicle to webhooks" in journal, journal

    # Not an f-string: the batch is JSON, whose braces Python would take for expressions.
    result = machine.succeed("curl -sf " + base + """/api/v1/events \
      -H 'Content-Type: application/json' --data-binary @- <<'EOF'
    ${batch}
    EOF""")
    assert '"stored":4' in result, result

    players = page("/worlds/${world}/players")
    assert "Alice" in players and "Nix Test World" in players, players

    wait_for("/worlds/${world}/chronicle", "Here begins the Chronicle of Nix Test World")
    wait_for("/worlds/${world}/chronicle", "players/Alice")

    # Stats survive a restart: they're in Postgres, not memory.
    machine.systemctl("restart realmkeeper-web.service")
    wait_for("/worlds/${world}/players", "Alice")
  '';
}
