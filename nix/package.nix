{
  lib,
  buildGoModule,
  makeWrapper,
  python3,
  wayland,
  gtk3,
  glib,
  version,
}:
buildGoModule {
  pname = "copier";
  inherit version;

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      (lib.fileset.fileFilter (file: file.hasExt "go" || file.hasExt "py") ../.)
      ../go.mod
      ../go.sum
      ../protocols
    ];
  };
  vendorHash = "sha256-DLY5UEeBZN/fz+qDZ+Nni9DyzIayMP5rAjQJPyK1yQc=";
  subPackages = [ "." ];

  # The desktop helper is Python and loads these libraries by name.
  # fusermount3 must be setuid, so it comes from the system.
  nativeBuildInputs = [ makeWrapper ];
  postInstall = ''
    wrapProgram $out/bin/copier \
      --suffix PATH : ${lib.makeBinPath [ python3 ]} \
      --suffix LD_LIBRARY_PATH : ${
        lib.makeLibraryPath [
          wayland
          gtk3
          glib
        ]
      }
  '';

  meta = {
    description = "One clipboard for your desktops, servers and agents";
    homepage = "https://github.com/0mega24/copier";
    license = lib.licenses.mit;
    mainProgram = "copier";
    platforms = lib.platforms.linux;
  };
}
