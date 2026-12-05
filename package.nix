{
  lib,
  buildGoModule,
  version ? "0.1.0",
  src ? ./.,
}:

buildGoModule {
  pname = "nix-alias-browser";
  inherit version src;

  # After changing go.mod/go.sum: set to lib.fakeHash, run `nix build`,
  # and paste the "got:" hash from the error here.
  vendorHash = lib.fakeHash;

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
