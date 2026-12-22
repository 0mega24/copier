{
  lib,
  buildGoModule,
  version,
}:
buildGoModule {
  pname = "copier";
  inherit version;

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      (lib.fileset.fileFilter (file: file.hasExt "go") ../.)
      ../go.mod
      ../go.sum
    ];
  };
  vendorHash = "sha256-y0BjvGxTVYyHzOcTJ5sIoSqIgJxaeVXZDzMWdIS2OYw=";
  subPackages = [ "." ];
  env.CGO_ENABLED = 0;

  # Mounted files need fusermount3. It must be setuid, so it comes from the system.
  meta = {
    description = "One clipboard for your desktops, servers and agents";
    homepage = "https://github.com/0mega24/copier";
    license = lib.licenses.mit;
    mainProgram = "copier";
    platforms = lib.platforms.linux;
  };
}
