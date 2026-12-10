# The Go backend: ingests the mod's event batches and serves the stats site.
{ lib, buildGoModule }:

buildGoModule {
  pname = "civsim-web";
  version = "0.1.0";

  # Only web/, without its docs, goes into the build, so changes to the mod or the docs don't
  # rebuild it.
  src = lib.fileset.toSource {
    root = ../web;
    fileset = lib.fileset.difference ../web (lib.fileset.fileFilter (file: file.hasExt "md") ../web);
  };

  # Update when go.mod or go.sum changes: set lib.fakeHash, build, and copy the hash it reports.
  vendorHash = "sha256-8KYQFAhQ5bnxWj28/JmY++N9XVCdj1TvAa/vxHJ7gdc=";

  # Development tools, not part of the service.
  excludedPackages = [
    "cmd/devseed"
    "tools/genicons"
  ];

  # Nothing needs cgo; without it the binary is static.
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
  ];

  # The module's last path element is "web"; name the binary after the service.
  postInstall = ''
    mv $out/bin/web $out/bin/civsim-web
  '';

  # The unit tests run in the build. The integration tests that need Postgres skip themselves
  # (CIVSIM_TEST_DATABASE_URL is unset); the NixOS test in nix/test.nix covers a real database.

  meta = {
    description = "Stats backend and live site for the Civilization Simulator Vintage Story mod";
    homepage = "https://github.com/jaksonkallio/civilization-simulator";
    mainProgram = "civsim-web";
    platforms = lib.platforms.linux ++ lib.platforms.darwin;
  };
}
