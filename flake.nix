{
  description = "Realmkeeper: a Vintage Story server mod and the stats site it feeds";

  # The same release as the NixOS host it's deployed to, so the module's options match.
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";

  outputs =
    { self, nixpkgs }:
    let
      inherit (nixpkgs) lib;
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "aarch64-darwin"
      ];
      forAllSystems = f: lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      packages = forAllSystems (pkgs: rec {
        realmkeeper-web = pkgs.callPackage ./nix/package.nix { };
        default = realmkeeper-web;
      });

      # services.realmkeeper-web: the backend as a systemd service, with a local Postgres by default.
      nixosModules = rec {
        realmkeeper-web = import ./nix/module.nix self;
        default = realmkeeper-web;
      };

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.gopls
            pkgs.postgresql # psql, and a server for the integration tests
          ];
        };
      });

      checks = forAllSystems (
        pkgs:
        {
          package = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
        }
        # Boots a VM running the module against a real Postgres.
        // lib.optionalAttrs pkgs.stdenv.hostPlatform.isLinux {
          nixos = pkgs.testers.runNixOSTest (import ./nix/test.nix self);
        }
      );

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
