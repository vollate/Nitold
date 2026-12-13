{
  description = "Nitold development shell";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { nixpkgs, ... }: {
    devShells = nixpkgs.lib.genAttrs [
      "x86_64-linux"
      "aarch64-linux"
      "x86_64-darwin"
      "aarch64-darwin"
    ] (system:
      let
        pkgs = nixpkgs.legacyPackages.${system};
      in {
        default = pkgs.mkShell {
          packages = [
            pkgs.poppler-utils
            pkgs.go
            pkgs.deno
            pkgs.nodejs_24
            pkgs.pnpm
            pkgs.just
            pkgs.postgresql
          ];

          shellHook = ''
            export NITOLD_FLAKE_SHELL=1
            # An explicit empty directory selects PATH; a _FILE setting is exclusive.
            if [[ -z ''${NITOLD_POPPLER_BIN_DIR+x} && -z ''${NITOLD_POPPLER_BIN_DIR_FILE+x} ]]; then
              export NITOLD_POPPLER_BIN_DIR="${pkgs.poppler-utils}/bin"
            fi
          '';
        };
      });
  };
}
