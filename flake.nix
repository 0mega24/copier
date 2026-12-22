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
            typos
            nixfmt
            statix
            deadnix
            actionlint
            zizmor
          ];
        };
        # Apart from the default shell: only the desktop tests need a compositor.
        desktop = pkgs.mkShell {
          packages = with pkgs; [
            go
            labwc
            wl-clipboard
            xclip
            xvfb-run
          ];
        };
      });

      checks = forAllSystems (pkgs: {
        package = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt);
    };
}
