{
  description = "copier: one clipboard for your desktops, servers and agents";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      inherit (nixpkgs) lib;
      systems = [
        "x86_64-linux"
        "aarch64-linux"
      ];
      forAllSystems = f: lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
      version = "0-unstable-${self.shortRev or self.dirtyShortRev or "dirty"}";
    in
    {
      packages = forAllSystems (pkgs: rec {
        copier = pkgs.callPackage ./nix/package.nix { inherit version; };
        default = copier;
      });

      overlays.default = final: _prev: {
        copier = final.callPackage ./nix/package.nix { inherit version; };
      };

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go
            golangci-lint
            govulncheck
            python3
            ruff
            typos
            nixfmt
            statix
            deadnix
            actionlint
            zizmor
          ];
          LD_LIBRARY_PATH = lib.makeLibraryPath [ pkgs.wayland ];
        };
        # Apart from the default shell, because GTK is large and only `make test x11` needs it.
        x11 = pkgs.mkShell {
          packages = with pkgs; [
            go
            python3
            xvfb-run
          ];
          LD_LIBRARY_PATH = lib.makeLibraryPath (
            with pkgs;
            [
              gtk3
              glib
              libx11
            ]
          );
        };
      });

      checks = forAllSystems (pkgs: {
        package = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
