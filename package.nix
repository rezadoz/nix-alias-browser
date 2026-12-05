{
  lib,
  buildGoModule,
  version ? "0.1.1",
}:

buildGoModule {
  pname = "nix-alias-browser";
  inherit version;

  # Only the Go sources, so README or flake edits don't trigger a rebuild.
  src = lib.fileset.toSource {
    root = ./.;
    fileset = lib.fileset.unions [
      ./go.mod
      ./go.sum
      (lib.fileset.fileFilter (file: file.hasExt "go") ./.)
    ];
  };

  # After changing go.mod/go.sum: set to lib.fakeHash, run `nix build`,
  # and paste the "got:" hash from the error here.
  vendorHash = "sha256-By+dEBQld/S9XXdrKqZJbN5XQwB/yoo/byjBZcbcMRY=";

  ldflags = [
    "-s"
    "-w"
    "-X main.version=${version}"
  ];

  meta = {
    description = "Searchable TUI for the shell aliases in your NixOS and Home Manager config";
    homepage = "https://github.com/rezadoz/nix-alias-browser";
    license = lib.licenses.mit;
    mainProgram = "nix-alias-browser";
    platforms = lib.platforms.unix;
  };
}
