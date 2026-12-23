# Writ.app and its root helper, as one package: the helper is built to answer
# only this exact build of the app.
#
# nixpkgs' Swift (5.10) can't read the macOS 26 SDK, which has the Secure
# Enclave's ML-KEM, so this compiles with the Xcode installed on the machine.
# That makes it an impure build: it needs Xcode 26+, and a Nix sandbox that's
# off (macOS's default) or "relaxed".
{
  lib,
  stdenvNoCC,
  librsvg,
}:
stdenvNoCC.mkDerivation {
  pname = "writ-mac";
  version = "0.1.0";

  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.unions [
      ./App
      ./Core
      ./Helper
      ./Tests
      ./Info.plist
      ./Writ.svg
      ../internal/grantcert/testdata/vectors.json
    ];
  };

  __noChroot = true;
  nativeBuildInputs = [ librsvg ];

  buildPhase = ''
    runHook preBuild
    export HOME=$TMPDIR
    unset SDKROOT DEVELOPER_DIR
    swiftc() {
      /usr/bin/xcrun --sdk macosx swiftc -swift-version 5 -O -whole-module-optimization \
        -target arm64-apple-macosx26.0 -module-cache-path $TMPDIR/modules "$@"
    }

    mkdir -p Writ.app/Contents/{MacOS,Resources} Writ.iconset
    swiftc -parse-as-library -module-name Writ macos/Core/*.swift macos/App/*.swift -o Writ.app/Contents/MacOS/Writ
    cp macos/Info.plist Writ.app/Contents/Info.plist
    for size in 16 32 128 256 512; do
      rsvg-convert -w $size -h $size macos/Writ.svg -o Writ.iconset/icon_''${size}x$size.png
      rsvg-convert -w $((size * 2)) -h $((size * 2)) macos/Writ.svg -o Writ.iconset/icon_''${size}x$size@2x.png
    done
    /usr/bin/iconutil -c icns Writ.iconset -o Writ.app/Contents/Resources/Writ.icns

    # The hardened runtime keeps other processes from debugging the app or
    # loading code into it, and is part of what the hash covers.
    /usr/bin/codesign --force --sign - --options runtime --identifier ly.hall.writ Writ.app
    cdhash=$(/usr/bin/codesign -dvvv Writ.app 2>&1 | sed -n 's/^CDHash=//p')
    [[ $cdhash =~ ^[0-9a-f]{40}$ ]] || { echo "no cdhash for the app: '$cdhash'"; exit 1; }
    echo "let appCDHash = \"$cdhash\"" > AppCDHash.swift

    swiftc -module-name WritApproverHelper macos/Core/HelperProtocol.swift AppCDHash.swift macos/Helper/main.swift \
      -o writ-approver-helper
    /usr/bin/codesign --force --sign - --options runtime --identifier ly.hall.writ.approver-helper writ-approver-helper

    swiftc -module-name WritTests macos/Core/*.swift macos/Tests/main.swift -o tests
    runHook postBuild
  '';

  doCheck = true;
  checkPhase = ''
    runHook preCheck
    ./tests internal/grantcert/testdata/vectors.json
    /usr/bin/codesign --verify --strict Writ.app
    runHook postCheck
  '';

  installPhase = ''
    runHook preInstall
    mkdir -p $out/Applications $out/libexec
    cp -R Writ.app $out/Applications/
    install -m 755 writ-approver-helper $out/libexec/
    runHook postInstall
  '';

  # Stripping or patching would break the signatures.
  dontFixup = true;

  meta = {
    description = "Approve writ's SSH access requests from a Mac, with Touch ID";
    platforms = [ "aarch64-darwin" ];
  };
}
