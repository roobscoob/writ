{
  description = "writ: short-lived, phone-approved, fully recorded SSH access for agents";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs =
    {
      self,
      nixpkgs,
      flake-utils,
    }:
    # Not x86_64-darwin, which nixpkgs-unstable no longer has.
    flake-utils.lib.eachSystem [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ] (
      system:
      let
        pkgs = import nixpkgs {
          inherit system;
          config = {
            allowUnfree = true;
            android_sdk.accept_license = true;
          };
        };
        android = pkgs.androidenv.composeAndroidPackages {
          platformVersions = [ "36" ];
          buildToolsVersions = [ "36.0.0" ];
        };
        lib = pkgs.lib;

        # writ-server, writ-outpost and writ, static (no cgo).
        writ = pkgs.buildGoModule {
          pname = "writ";
          version = "0.1.0";
          src = lib.fileset.toSource {
            root = ./.;
            fileset = lib.fileset.unions [
              ./go.mod
              ./go.sum
              ./cmd
              ./internal
            ];
          };
          vendorHash = "sha256-Cx5TA7qWf6dEPe+K0WvAUpwwspWniZ2QCP9hhL25Ji0=";
          env.CGO_ENABLED = "0";
          # The outpost tests need a network and a real user.
          doCheck = false;
        };
        # Changes with the build, so a new image gets a new tag.
        tag = builtins.substring 11 12 writ.outPath;
      in
      {
        packages = {
          inherit writ;
          default = writ;

          # writ-server for kokuzo's k3s (deploy/kokuzo).
          serverImage = pkgs.dockerTools.buildLayeredImage {
            name = "kokuzo.tailc38f.ts.net/writ-server";
            inherit tag;
            contents = [ pkgs.dockerTools.caCertificates ];
            extraCommands = "mkdir -m 1777 tmp";
            config = {
              Entrypoint = [ "${writ}/bin/writ-server" ];
              Cmd = [
                "-db"
                "/data/writ.db"
                "serve"
                "-listen"
                "0.0.0.0:8080"
              ];
              User = "10001:10001";
              Env = [ "SSL_CERT_FILE=/etc/ssl/certs/ca-bundle.crt" ];
              ExposedPorts."8080/tcp" = { };
            };
          };
        };

        devShells.default = pkgs.mkShell {
          packages = [
            pkgs.go
            pkgs.gopls
            pkgs.gotools
            pkgs.sqlite
            pkgs.just
          ];
        };

        # The Android app (android/): `nix develop .#android`.
        devShells.android = pkgs.mkShell rec {
          packages = [
            android.androidsdk
            pkgs.gradle
            pkgs.jdk17
          ];
          ANDROID_HOME = "${android.androidsdk}/libexec/android-sdk";
          ANDROID_SDK_ROOT = ANDROID_HOME;
          # AGP otherwise downloads its own aapt2, which can't run on NixOS
          # and needn't be fetched here.
          GRADLE_OPTS = "-Dorg.gradle.project.android.aapt2FromMavenOverride=${ANDROID_HOME}/build-tools/36.0.0/aapt2";
        };

        formatter = pkgs.nixfmt-tree;
      }
    )
    // {
      # The outpost on a NixOS machine: the agent user (uid 2222) and the
      # service. The config, which holds the outpost token, stays out of the
      # store, at /var/lib/writ-outpost/outpost.json.
      nixosModules.outpost =
        {
          config,
          lib,
          pkgs,
          ...
        }:
        let
          cfg = config.services.writ-outpost;
        in
        {
          options.services.writ-outpost = {
            enable = lib.mkEnableOption "the writ outpost";
            package = lib.mkOption {
              type = lib.types.package;
              default = self.packages.${pkgs.stdenv.hostPlatform.system}.writ;
            };
            configFile = lib.mkOption {
              type = lib.types.str;
              default = "/var/lib/writ-outpost/outpost.json";
            };
          };
          config = lib.mkIf cfg.enable {
            users.groups.agent.gid = 2222;
            users.users.agent = {
              isSystemUser = true;
              uid = 2222;
              group = "agent";
              home = "/var/lib/writ-agent";
              createHome = true;
              shell = pkgs.bashInteractive;
              description = "writ runs agent commands as this user";
            };
            systemd.services.writ-outpost = {
              description = "writ outpost";
              wantedBy = [ "multi-user.target" ];
              wants = [ "network-online.target" ];
              after = [
                "network-online.target"
                "tailscaled.service"
              ];
              serviceConfig = {
                ExecStart = "${cfg.package}/bin/writ-outpost -config ${cfg.configFile}";
                Restart = "always";
                RestartSec = 5;
                StateDirectory = "writ-outpost";
                StateDirectoryMode = "0700";
              };
            };
          };
        };
    };
}
