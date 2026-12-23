# writ for Android

The approver app: pairs with a writ server, notifies you of requests, and
approves them by signing the certificate with an RSA-4096 CA key in the
Android Keystore. Each signature needs your fingerprint, face or PIN; the key
never leaves the phone. `ssh/CertBuilder.kt` must build exactly what
`internal/grantcert` does.

```sh
nix develop ..#android
./gradlew :app:testDebugUnitTest :app:assembleDebug
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

## Push

Without `app/google-services.json` the app builds without Firebase and polls
every 15 minutes instead. To turn on FCM, add an Android app with package
`ly.hall.writ` to a Firebase project, drop its `google-services.json` in
`app/`, and rebuild. The app sends its token to the server on pairing and
whenever it changes, and expects data messages
`{type, grant_id, title, body}`, where type is `grant_requested`,
`grant_extended`, or `grant_decided` (by another approver).

## On-device test

`DeviceTest` checks the parts that need a real phone but no person: the
Keystore key, that it won't sign unconfirmed, the token's encryption, pairing,
and the poll worker's notification. It runs with the screen locked. With a
local server reachable through `adb reverse tcp:18081 tcp:18081`:

```sh
./gradlew :app:installDebug :app:installDebugAndroidTest
R=ly.hall.writ.test/androidx.test.runner.AndroidJUnitRunner
adb shell am instrument -w -e server http://localhost:18081 -e code ABCD-EFGH -e class ly.hall.writ.DeviceTest#caKeyAndPairing $R
adb shell am instrument -w -e poll 1 -e class ly.hall.writ.DeviceTest#pollNotifies $R
adb shell pm clear ly.hall.writ   # afterwards; this also deletes the CA key
```
