{
  description = "Trace CLI: local keyframes of coding-agent turns, with rewind, fork and line-level attribution";

  inputs = {
    # go_1_27 on this branch is Go 1.27.4. go.mod selects Go 1.27.5, which a
    # Nix build does not download; update this input once its go_1_27 is 1.27.5.
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";
    # nixpkgs 26.11 no longer evaluates for Intel macOS. 26.05 is the last
    # branch that does, and its go_1_27 is the same Go 1.27.4.
    nixpkgs-intel-darwin.url = "github:NixOS/nixpkgs/nixpkgs-26.05-darwin";
  };

  outputs =
    {
      self,
      nixpkgs,
      nixpkgs-intel-darwin,
    }:
    let
      version = "0.0.2";
      lib = nixpkgs.lib;
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      pkgsFor =
        system:
        if system == "x86_64-darwin" then
          nixpkgs-intel-darwin.legacyPackages.${system}
        else
          nixpkgs.legacyPackages.${system};
      forAllSystems = f: lib.genAttrs systems (system: f (pkgsFor system));

      # The release build stamps the commit and its time (see .goreleaser.yaml
      # and the coordinated platform build). A flake knows both for a clean tree.
      commit = self.rev or self.dirtyRev or "unknown";
      stamp = self.lastModifiedDate or "19700101000000";
      part = start: length: builtins.substring start length stamp;
      date = "${part 0 4}-${part 4 2}-${part 6 2}T${part 8 2}:${part 10 2}:${part 12 2}Z";

      traceFor =
        pkgs:
        (pkgs.buildGoModule.override { go = pkgs.go_1_27; }) {
          pname = "trace";
          inherit version;

          # Only what `go build ./cmd/trace` reads, so that documentation and
          # packaging changes do not rebuild the binary.
          src = lib.fileset.toSource {
            root = ./.;
            fileset = lib.fileset.unions [
              ./go.mod
              ./go.sum
              ./cmd
              ./internal
            ];
          };

          vendorHash = "sha256-O8+lFhLXriL4TVKjx9KVnKYkg0X+XYYFBOaHupKQltw=";

          subPackages = [ "cmd/trace" ];
          env.CGO_ENABLED = 0;
          ldflags = [
            "-s"
            "-w"
            "-X main.version=${version}"
            "-X main.commit=${commit}"
            "-X main.date=${date}"
          ];

          # The cmd/trace tests run Git, which the build sandbox does not
          # provide. CI runs the test suite through `make lint test`.
          doCheck = false;

          nativeBuildInputs = [ pkgs.installShellFiles ];
          postInstall = ''
            ln -s trace $out/bin/trc
          ''
          + lib.optionalString (pkgs.stdenv.buildPlatform.canExecute pkgs.stdenv.hostPlatform) ''
            installShellCompletion --cmd trace \
              --bash <($out/bin/trace completion bash) \
              --fish <($out/bin/trace completion fish) \
              --zsh <($out/bin/trace completion zsh)
          '';

          doInstallCheck = true;
          installCheckPhase = ''
            runHook preInstallCheck
            $out/bin/trace version | grep -F "trace ${version} "
            $out/bin/trc version | grep -F "trace ${version} "
            runHook postInstallCheck
          '';

          meta = {
            description = "Local keyframes of coding-agent turns, with rewind, fork and line-level attribution";
            homepage = "https://usetrace.si";
            license = lib.licenses.asl20;
            mainProgram = "trace";
            platforms = systems;
          };
        };
    in
    {
      packages = forAllSystems (
        pkgs:
        let
          trace = traceFor pkgs;
        in
        {
          inherit trace;
          default = trace;
        }
      );

      apps = forAllSystems (pkgs: {
        default = {
          type = "app";
          program = lib.getExe (traceFor pkgs);
          meta.description = "Run the Trace CLI";
        };
      });

      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.go_1_27
            pkgs.gopls
            pkgs.go-tools
            pkgs.govulncheck
            pkgs.gnumake
            pkgs.git
            pkgs.python3
            pkgs.shellcheck
          ];
        };
      });
    };
}
