{
  description = "gmaps-timeline-sync";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs }:
    let
      systems = [
        "aarch64-linux"
        "x86_64-linux"
      ];
      forAllSystems = f: nixpkgs.lib.genAttrs systems (system: f nixpkgs.legacyPackages.${system});
    in
    {
      overlays.default = final: _prev: {
        gmaps-timeline-sync = final.callPackage ./nix/package.nix { };
        gmaps-timeline-login = final.callPackage ./nix/login-package.nix { };
      };

      packages = forAllSystems (pkgs: rec {
        default = gmaps-timeline-sync;
        gmaps-timeline-sync = pkgs.callPackage ./nix/package.nix { };
        gmaps-timeline-login = pkgs.callPackage ./nix/login-package.nix { };
      });

      nixosModules.default = ./nix/nixos.nix;
      homeModules.default = ./nix/home.nix;
      homeManagerModules.default = ./nix/home.nix;

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.nodejs
            pkgs.just
            pkgs.nixfmt
            pkgs.shellcheck
          ];
          shellHook = ''
            export CGO_ENABLED=0
          '';
        };
      });

      formatter = forAllSystems (pkgs: pkgs.nixfmt-tree);

      checks = forAllSystems (pkgs: {
        package = self.packages.${pkgs.stdenv.hostPlatform.system}.gmaps-timeline-sync;
        login = self.packages.${pkgs.stdenv.hostPlatform.system}.gmaps-timeline-login;
        format =
          pkgs.runCommand "gmaps-timeline-sync-format"
            {
              nativeBuildInputs = [
                pkgs.go
                pkgs.nodejs
                pkgs.nixfmt
              ];
            }
            ''
              cd ${./.}
              test -z "$(gofmt -l *.go)"
              node --check gmaps-timeline-login
              node --check gmaps-timeline-places
              node --check tests/fake-google.mjs
              nixfmt --check flake.nix nix/*.nix
              touch $out
            '';
        node-tests =
          pkgs.runCommand "gmaps-timeline-sync-node-tests"
            {
              nativeBuildInputs = [ pkgs.nodejs ];
            }
            ''
              cd ${./.}
              node --test login_test.mjs places_test.mjs
              touch $out
            '';
        home = import ./nix/home-check.nix { inherit pkgs; };
        nixos = import ./nix/nixos-check.nix { inherit pkgs; };
        vm-test = import ./nix/vm-test.nix { inherit pkgs; };
      });
    };
}
