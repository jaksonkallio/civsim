# services.civsim-web: the Civilization Simulator backend as a systemd service.
self:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.services.civsim-web;
  inherit (lib)
    mkEnableOption
    mkIf
    mkOption
    optionalAttrs
    optionals
    types
    ;
in
{
  options.services.civsim-web = {
    enable = mkEnableOption "the Civilization Simulator stats backend and site";

    package = mkOption {
      type = types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = lib.literalExpression "civilization-simulator.packages.\${system}.default";
      description = "The civsim-web package to run.";
    };

    address = mkOption {
      type = types.str;
      default = "127.0.0.1";
      description = ''
        Address to listen on. The default only accepts local connections, e.g. from a reverse
        proxy; use "0.0.0.0" to accept the mod's batches and site visitors directly.
      '';
    };

    port = mkOption {
      type = types.port;
      default = 8080;
      description = "Port to listen on, for both the ingest API and the site.";
    };

    openFirewall = mkOption {
      type = types.bool;
      default = false;
      description = "Open the port in the firewall.";
    };

    database = {
      createLocally = mkOption {
        type = types.bool;
        default = true;
        description = ''
          Run PostgreSQL on this host with a "civsim" database and role, reached over the Unix
          socket with peer authentication (so no password). Turn off to use another database:
          set DATABASE_URL in environmentFile, or database.url if it holds no password.
        '';
      };

      url = mkOption {
        type = types.nullOr types.str;
        default = null;
        example = "postgres://civsim@db.internal/civsim?sslmode=require";
        description = ''
          Postgres URL, when the database isn't created locally. It ends up in the world-readable
          Nix store, so don't put a password in it: set DATABASE_URL in environmentFile instead.
        '';
      };
    };

    publicUrl = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "https://civsim.example.com";
      description = "Where the site is reachable (CIVSIM_PUBLIC_URL). Webhook messages link to it.";
    };

    webhooksFile = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "/run/secrets/civsim-webhooks.json";
      description = ''
        The webhooks file (CIVSIM_WEBHOOKS_FILE) that new Chronicle entries are mirrored to; see
        web/README.md. It holds webhook URLs, which are secrets, so give its path as a string
        (a Nix path would be copied into the store). The service reads it as a systemd
        credential, so it can stay readable by root alone.
      '';
    };

    environmentFile = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "/run/secrets/civsim.env";
      description = ''
        A file of extra environment variables for secrets, e.g. CIVSIM_API_KEY=… (which the mod
        must then send as its ApiKey) or DATABASE_URL. Read by systemd, so it can stay readable
        by root alone.
      '';
    };

    timeZone = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "America/Chicago";
      description = "Time zone the site shows times in. Default: the system's (time.timeZone).";
    };

    debug = mkEnableOption "debug logging (a line per ingested batch)";
  };

  config = mkIf cfg.enable {
    assertions = [
      {
        assertion = cfg.database.createLocally || cfg.database.url != null || cfg.environmentFile != null;
        message = "services.civsim-web needs a database: database.createLocally, database.url, or DATABASE_URL in environmentFile.";
      }
      {
        assertion = !(cfg.database.createLocally && cfg.database.url != null);
        message = "services.civsim-web: database.url is for an external database; turn off database.createLocally to use it.";
      }
    ];

    services.postgresql = mkIf cfg.database.createLocally {
      enable = true;
      ensureDatabases = [ "civsim" ];
      ensureUsers = [
        {
          name = "civsim";
          ensureDBOwnership = true;
        }
      ];
    };

    users.users.civsim = {
      isSystemUser = true;
      group = "civsim";
    };
    users.groups.civsim = { };

    networking.firewall.allowedTCPPorts = mkIf cfg.openFirewall [ cfg.port ];

    systemd.services.civsim-web = {
      description = "Civilization Simulator stats backend and site";
      wantedBy = [ "multi-user.target" ];
      after = [
        "network.target"
      ]
      ++ optionals cfg.database.createLocally [
        "postgresql.service"
        # Where newer nixpkgs creates the database and role (ensureDatabases, ensureUsers).
        "postgresql-setup.service"
      ];
      requires = optionals cfg.database.createLocally [ "postgresql.service" ];

      environment = {
        LISTEN_ADDR = "${cfg.address}:${toString cfg.port}";
      }
      // optionalAttrs cfg.database.createLocally {
        # Peer authentication over the socket: the service runs as the civsim user.
        DATABASE_URL = "postgres:///civsim?host=/run/postgresql&user=civsim";
      }
      // optionalAttrs (cfg.database.url != null) { DATABASE_URL = cfg.database.url; }
      // optionalAttrs (cfg.publicUrl != null) { CIVSIM_PUBLIC_URL = cfg.publicUrl; }
      // optionalAttrs (cfg.webhooksFile != null) {
        # %d is the service's credentials directory, where LoadCredential puts the file.
        CIVSIM_WEBHOOKS_FILE = "%d/webhooks";
      }
      // optionalAttrs (cfg.timeZone != null) { TZ = cfg.timeZone; }
      // optionalAttrs cfg.debug { DEBUG = "1"; };

      serviceConfig = {
        ExecStart = lib.getExe cfg.package;
        User = "civsim";
        Group = "civsim";
        EnvironmentFile = optionals (cfg.environmentFile != null) [ cfg.environmentFile ];
        LoadCredential = optionals (cfg.webhooksFile != null) [ "webhooks:${cfg.webhooksFile}" ];
        Restart = "on-failure";
        RestartSec = 5;

        # It needs the network and the Postgres socket, and nothing else of the system.
        CapabilityBoundingSet = "";
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        NoNewPrivileges = true;
        PrivateDevices = true;
        PrivateTmp = true;
        ProcSubset = "pid";
        ProtectClock = true;
        ProtectControlGroups = true;
        ProtectHome = true;
        ProtectHostname = true;
        ProtectKernelLogs = true;
        ProtectKernelModules = true;
        ProtectKernelTunables = true;
        ProtectProc = "invisible";
        ProtectSystem = "strict";
        RestrictAddressFamilies = [
          "AF_INET"
          "AF_INET6"
          "AF_UNIX"
        ];
        RestrictNamespaces = true;
        RestrictRealtime = true;
        RestrictSUIDSGID = true;
        SystemCallArchitectures = "native";
        SystemCallFilter = [
          "@system-service"
          "~@privileged"
        ];
        UMask = "0077";
      };
    };
  };
}
