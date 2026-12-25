# Equalizer - 10-band equalizer and sound enhancer for Sailfish OS

**Made for Jolla phones running Sailfish OS.** Tested on the Jolla Phone (2026) with Sailfish OS 5.2 and Android App Support (Android 15).

## What it does for you

Sailfish OS has no equalizer. This adds one for everything you listen to, in Sailfish apps and Android apps alike, on the phone's speaker, on wired or USB headphones and on Bluetooth headphones.

- **Shape the sound by dragging a curve**: ten bands from deep bass (31 Hz) to air (16 kHz). Drag a dot up or down, or slide a finger across to reshape several at once.
- **Presets**: Flat, Bass boost, Treble boost, Vocal, Rock, Pop, Classical, Loudness, and your own Custom curve, which is kept when you try a preset.
- **Sound enhancer**, similar to the "Dolby" style options on other phones: wider stereo, richer bass on small speakers, and a loudness setting that makes quiet parts easier to hear. Modes for Music, Movie and Voice, or mix your own.
- **Bluetooth headphones too**: when Bluetooth headphones connect, the equalizer follows the sound to them, and back to the phone when they disconnect.
- **Speaker protection** (always on): keeps the phone's own speaker from being damaged. Bass the speaker cannot play is filtered out and peaks are kept a little lower, so boosts never overdrive it.
- **Bluetooth protection** (a switch, on by default): keeps Bluetooth speakers and headphones from being overdriven. Only the deepest rumble, below about 35 Hz, is filtered out and peaks are kept a little lower. A warning under the switch explains that small Bluetooth speakers can be damaged with it off. Wired and USB headphones always get the full range. The right protection switches on by itself when the output changes.
- **Better app calls** (Discord, Teams and other Android apps): Sailfish puts app calls in a phone-call mode with a 16 kHz microphone and heavy voice processing, and switches Bluetooth headphones to their 8 kHz call mode. With the Equalizer, app calls keep the normal 48 kHz sound path: you hear the others in full quality, also on Bluetooth headphones. With Bluetooth headphones your voice is picked up by the phone's own microphone, so keep the phone near you. The app's own echo cancelling does the rest. Phone calls over the mobile network are not changed.
- **Bluetooth HD voice** (a switch, off by default): phone calls on Bluetooth headphones in wideband (16 kHz) instead of 8 kHz, when the headphones support it. Clearer voices both ways. Takes effect after a restart of the phone. If your phone's audio chip does not accept it, the app says so and calls stay as they were.
- **Bluetooth music quality**: Standard (SBC), High (SBC XQ 453 kbit/s) or Highest (SBC XQ 552 kbit/s), as the level for all devices. SBC XQ is the same codec at a higher bitrate, so most headphones play it; those that refuse a level get the next lower one by themselves. A few speakers accept SBC XQ but play it as noise (the Anker SoundCore 2 is one): known ones stay at Standard by themselves, and while a device plays music the app shows a second choice, **Quality for** that device, with what it plays now (for example "SBC XQ, 452 kbit/s") and why it is kept lower. The first time a device gets SBC XQ a notification asks whether it sounds right; tapping it sets that device to Standard. If the music stutters, choose a lower level.
- **Music during app calls**: with [an App Support change](#music-during-app-calls-needs-more) music can keep playing during Discord and other app calls. In an app call the volume keys set the voices; a **Music during call** slider in the top menu (shown only during an app call) and in the app sets the music, from silent up to its normal volume. Your normal music volume is never changed.
- **The equalizer never changes calls**, and nothing you hear is delayed.
- A hint warns you when strong boosts could distort loud songs, and fixes it with one tap.
- The app cover shows the preset and a mini curve, with an on/off button.

## Screenshot

<img src="docs/equalizer.jpg" width="260" alt="Equalizer with the response curve, presets and sound enhancer">
## Install

1. On your Jolla phone, allow apps from outside the Jolla Store: **Settings > Security > Untrusted software** and turn it on.
2. Download the latest **sfeq-...aarch64.rpm** from the [Releases page](https://github.com/Bigisoft/sfeq/releases/latest) on the phone.
3. Tap the downloaded file (in the browser's downloads or the File Manager) and confirm **Install**.

4. **Restart the phone once.** The equalizer starts with the sound service, so on a fresh install it begins working after that one restart. Open **Equalizer** from the app grid; until the restart it shows a reminder.

**Updating:** download the newer RPM from the Releases page and tap it; your settings are kept. A new version of the sound plugin itself is used from the next restart of the phone.

## How it works (technical)

Three parts: a LADSPA plugin that processes the audio inside PulseAudio, a small user service that routes streams and stores settings, and a Silica app.

### Plugin (`plugin/sfeq.c`, C, LADSPA label `sfeq`)

Installed as `/usr/lib64/ladspa/sfeq.so` and loaded at sound service start by `config/zz-sfeq.pa` (installed in `/etc/pulse/default_sailfish.pa.d/`) as `module-ladspa-sink` `sink.sfeq`, with `sink.deep_buffer` as its master, so it sits in front of the normal media path and never touches the call path.

- Settings are not LADSPA control ports: the plugin keeps `$HOME/.config/sfeq/bands` open and reads it 20 times a second (no memory mapping, so a damaged file cannot crash the sound service), 16 little-endian floats: `[0]` enabled, `[1]` preamp dB, `[2..11]` band gains dB, `[12]` stereo width, `[13]` bass enhancement, `[14]` loudness (0..1), `[15]` on speaker. Changes apply within a twentieth of a second, with no sink reload. A missing or short file means bypass.
- Chain: preamp, 10 RBJ peaking filters (31 Hz to 16 kHz, Q 1.41), bass enhancement (harmonics of the 40-150 Hz band, so small speakers suggest bass they cannot play), stereo widening (side signal above 200 Hz, bass stays centred), compressor with make-up gain, soft limiter.
- Speaker protection: a 4th-order Butterworth high-pass at 120 Hz after the bass enhancer, and the limiter ceiling lowered from 0 dB to about -1 dB. Applied when the speaker flag `[15]` is set, that is whenever the loudspeaker is the output.
- Bluetooth protection: the same filter at 35 Hz and the same -1 dB ceiling, applied when the Bluetooth flag `[16]` is set: an equalizer instance for a Bluetooth device exists and the user has not turned the protection off (`noBtProtect` in the settings). A bands file of 16 values (from an older service) means no Bluetooth protection.
- **Never unload `sink.sfeq` while PulseAudio runs**: on this PulseAudio build that crashes the sound service. Changes to the `.pa` file and a replaced plugin take effect at the next sound service start; the running one keeps the copy it loaded.

### Service (`daemon/`, Go, `/usr/bin/sfeq`, user unit `sfeq.service`)

- **Never loads an equalizer into a sound service that has not read the policy rule.** The policy module reads `xpolicy.conf.d/sfeq.conf` only at its start. Without the rule, the equalizer's own stream lands in the policy group `othermedia`; on the next route change (headphones, Bluetooth, a call) the policy detaches all streams of routed groups, the equalizer's stream first, then calls `pa_sink_input_start_move` on a stream still attached to the now detached filter sink, which can silence or crash the sound service (users saw audio disappear until PulseAudio was restarted). So after a fresh install nothing is loaded live: the app asks for one restart of the phone (the inode change time of the policy file against the sound service's `pid` file tells whether it has been read).
- If `sink.sfeq` is missing although the rule has been read (the `.pa` load failed, for example on a device without `sink.deep_buffer`), the service loads it once per run of the sound service, on `sink.deep_buffer` or the detected main output.
- **Bluetooth:** `sink.sfeq` stays on the phone output for good. For each Bluetooth sink the service loads a second instance, `sink.sfeq_bt_<device>`, with that sink as master and the same plugin and stream name (so the policy rule applies). When the Bluetooth sink goes away, PulseAudio does not rescue filter streams (`pa_sink_move_streams_to_default_sink` skips streams with an `origin_sink`), it kills that filter's stream, and `module-ladspa-sink` unloads itself: by design for the Bluetooth instance, which is why the main one is never put on a Bluetooth sink. Both instances read the same settings file.

- Exports `org.sfeq` at `/org/sfeq` on the session bus: `State()` returns the settings as JSON plus `active` (the sink is loaded) and `speaker` (the loudspeaker is the output); `Set(json)` clamps, stores (`~/.config/sfeq/settings.json`) and writes the band file in place.
- Moves media and game streams that the policy puts on `sink.deep_buffer` or on a Bluetooth sink (`bluez_sink.*`) to `sink.sfeq` as they appear (PulseAudio subscribe events), leaving calls, alarms, ringtones and system sounds alone. Streams on a Bluetooth sink go to that sink's own equalizer instance (see above).
- Watches the active port of the primary output to tell speaker from headphones, wired, USB or line out, and updates the speaker flag. While a Bluetooth equalizer instance exists the flag is off: the primary output's port stays on the speaker then, and both instances share the settings file, so the headphones' bass would otherwise be high-passed.
- **Bluetooth HD voice** (`daemon/hdvoice.go`): wideband speech needs two parts to agree. `module-bluez5-discover` offers mSBC to ofono only with `enable_msbc=true` (Sailfish loads it with `false`), and the audio chip must be told with the HAL parameter `bt_wbs=on` (through PulseAudio's `org.SailfishOS.AudioSystemPassthrough.set_parameters`), or it decodes the mSBC link as CVSD and plays a buzz. Nothing on Sailfish sends `bt_wbs`. The service does: when a Bluetooth card enters the handsfree profile it asks the card for the codec (`pactl send-message /card/<card>/bluez get-codec`) and sets `bt_wbs` to match, and `off` when the call ends, after a restart of the sound service and when it stops. `enable_msbc` is chosen when the sound service starts, by `config/bluez5_discover_custom.pa` (installed as `/etc/pulse/bluez5_discover_custom.pa`, which Sailfish's `default_sailfish.pa` includes instead of its own line): `true` only while the flag `~/.config/sfeq/hdvoice` exists (a nested `.ifexists` would be safer, but this PulseAudio refuses to start with one). The flag is created when the user turns HD voice on and a `bt_wbs` probe succeeded, and removed when it is turned off, by `sfeq --release` and on erase. The module is never reloaded live: unloading `module-bluez5-discover` makes this PulseAudio abort (`A handler is already registered for /MediaEndpoint`).
- **Bluetooth music quality** (`daemon/btcodec.go`): switches each Bluetooth card in A2DP mode to its level with `pactl send-message /card/<card>/bluez switch-codec`. The level is chosen per device, by the address in the card name (`bluez_card.XX_XX_...`): the device's own level if the user set one (`btDevices` in the settings, set with `SetBtDeviceCodec(address, codec)`; `Set` leaves it alone), else Standard if the device is in the quirks list, else the default level (`btCodec`); then lower, past levels the device refused (kept as `refused`) and past SBC XQ if its SBC capabilities lack dual channel. Switching while the headphones still set up their connection knocks them out of A2DP, so a card is switched only after 6 seconds in A2DP mode, one step at a time; a higher level is tried once per device while the service runs, going down is always allowed (BlueZ may reconnect a device with its last level). Changing the default level forgets all refusals, changing a device's level forgets that device's. `State` reports `btDevice` (`addr`, `name`, `codecNow`, `kbps`, `choice`, `reason`).
- **Device facts from BlueZ** (`daemon/bluez.go`): `org.freedesktop.DBus.ObjectManager.GetManagedObjects` on `org.bluez` (system bus); the device is found by its address. `Device1.Name` is matched against the quirks list, `Alias` is shown; the remote SBC endpoints (`MediaEndpoint1 Capabilities`) tell whether dual channel (needed by SBC XQ) is supported; the transport (`MediaTransport1 Configuration`) gives the real mode and bitpool, from which the bitrate is computed with the A2DP frame length formulas (`daemon/sbc.go`). Without BlueZ the card's own name for the device is used and the capabilities count as unknown (no dual channel check).
- **Quirks list** (`config/bt-quirks.conf`, installed as `/usr/share/sfeq/bt-quirks.conf`, plus your own `~/.config/sfeq/bt-quirks.conf`): devices that accept SBC XQ but play noise, seeded from the `sbc-xq` entries of PipeWire's `bluez-hardware.conf`. One device per line, `name <device name> no sbc-xq` (any case, the exact name) or `prefix <aa:bb:cc> no sbc-xq` (address prefix); `#` starts a comment. Read at every check, so an edit applies at the next connect.
- **SBC XQ notification** (`daemon/notify.go`): once per device after its first switch to SBC XQ, through `org.freedesktop.Notifications`; its tap action (`x-nemo-remote-action-default`, arguments as base64 QDataStream QVariants) calls `SetBtDeviceCodec(address, "sbc")`.
- **App calls** (`config/zz-sfeq-voip.conf`, installed in `/etc/pulse/xpolicy.conf.d/`): redefines the policy's `*foralien` card and device types (used only while an App Support app holds the `aliencall` resource). The droid card stays on its `default` profile instead of `communication`, and Bluetooth headphones stay in A2DP with the phone's built-in microphone. Later files in `xpolicy.conf.d` replace earlier sections of the same type, so the stock definitions are untouched and come back when the file is removed (from the next sound service start).
- **Music during app calls** (`daemon/callmusic.go`): while a sink-input of policy group `aliencall` exists, the service writes a "duck" value (`[17]` of the bands file, `1 - level²`) that the plugin applies smoothly (about 30 ms) after the limiter, also in bypass; media streams are routed through the equalizer sink during the call even with the equalizer off. Stream volumes, stream-restore entries and the volume bar are never touched, so nothing outlives the call. `SetCallMusic(i)` stores the level (`callMusic`), `State` reports `appCall` and `callMusicLevel`. The top menu slider (`topmenu/`, added once per phone by `/usr/lib/oneshot.d/sfeq-topmenu` after the media volume) folds to zero height outside calls and asks the service only while the menu is open.
- `config/sfeq-policy.conf` (installed as `/etc/pulse/xpolicy.conf.d/sfeq.conf`) puts the equalizer's own output stream in the policy group `internal`, so Sailfish's audio policy does not cork or limit it; the streams going through it keep their normal handling. The policy reads it at sound service start, so after a fresh install it applies from the next restart of the phone.

### App (`app/qml/`, Silica, Qt 5.6)

The response curve is drawn on a `Canvas` from the same RBJ formulas the plugin uses, so what you see is what you hear. Presets and enhancer modes are chip rows; settings are sent to the service 80 ms after the last change.

### Requirements

- Sailfish OS 5.x on aarch64 with PulseAudio 17. The `.pa` file attaches the equalizer to `sink.deep_buffer`, the main media output of current Jolla devices. On a device without it, that load fails harmlessly (`.nofail`) and the service loads the equalizer once on the detected main output instead: `sink.primary_output` or `sink.primary` if present, else the first droid sink that is not a special-purpose one (fast, low latency, VoIP, raw, offload, MMAP, haptic, call, USB). If there is none, the app says the phone is not supported and the sound is left unchanged. The output the equalizer plays on is read back from the sink's `device.master_device`, so the service never assumes the name.
- Android apps are covered through Android App Support, whose sound plays through the same sinks.

### Packaging and building from source

Equalizer is an RPM (`rpm/sfeq.spec`) built by GitHub Actions (`.github/workflows/rpm.yml`): a pushed version tag builds the plugin for glibc 2.28 with zig (`zig cc -target aarch64-linux-gnu.2.28 -D_DEFAULT_SOURCE -shared -fPIC -O2 -o sfeq.so plugin/sfeq.c -lm -lpthread`), cross-compiles the service (`CGO_ENABLED=0 GOOS=linux GOARCH=arm64`) and runs `rpmbuild --target aarch64` on Ubuntu, then attaches the RPM to the release.

The package installs `/usr/bin/sfeq`, `/usr/lib64/ladspa/sfeq.so`, `/usr/lib/systemd/user/sfeq.service` (enabled for all users with `systemctl --global enable` in `%post`, so it can be switched off like any service), `zz-sfeq.pa`, the policy file, the app under `/usr/share/sfeq` and its desktop file, and `/usr/libexec/sfeq/sfeq-session`, which the package scripts use to run the user-side steps in each running session. None of the scripts restarts the sound service, and all of them do nothing when no session runs (as during an OS update):

- **Install:** (re)starts the service. On a fresh install the equalizer starts at the next restart of the phone (see above). Installing over an older script install removes its copies in `/usr/local` and its wants link and keeps your settings; the old sink keeps playing until the next restart, which loads the plugin from the new path.
- **Update:** restarts the service with the new version.
- **Uninstall:** stops the service, moves the streams playing through an equalizer to the output it plays on (`sfeq --release`, from each sink's `device.master_device`) so nothing goes silent, and disables the service. The idle sinks stay loaded until the next restart of the phone or until their Bluetooth sink goes away.

To build locally on Linux, install `rpm`, Go and zig, then follow the steps in the workflow file.

## Update notices

Once a day the phone asks GitHub whether a newer version of this add-on is out. If there is one, you get a notification and a line at the top of the app; tap it to open the download page, then install the new RPM as before. Nothing is downloaded or installed on its own, and the notice goes away once the update is installed. Turn it off with the **Check for updates** switch at the bottom of the app, or in a terminal on the phone with `dconf write /apps/sfupdate/enabled false` (this turns it off for all add-ons from the same author; `dconf reset /apps/sfupdate/enabled` turns it back on).

Technical: the user timer `sfeq-update.timer` (enabled for all users with `systemctl --global enable`, runs 10 minutes after the session starts and then hourly) runs `/usr/libexec/sfeq/sfupdate-check`. Each add-on registers itself in `/usr/share/sfupdate/repos.d/sfeq` and ships its own copy of the script; the first run of a day checks every registered add-on in one go (`https://api.github.com/repos/<repo>/releases/latest`, no account or token, so only public repositories), the others find it done (state and lock in `~/.cache/sfupdate`). A newer version is kept in dconf `/apps/sfupdate/available/<package>` for the apps and announced once per version with a notification whose tap action opens the release page in the browser. On every run, and right after an install, notices for versions now installed are withdrawn.

## Music during app calls needs more

Sailfish's App Support throws Android music away while an app call runs, so on its own the Equalizer cannot keep music playing in a Discord call: the call music slider then has nothing to turn down. Making App Support pass the music on means changing one of Jolla's closed program files, which this add-on does not do. Phone calls over the mobile network always stop music.

## Something went wrong?

Commands below go in the **Terminal** app (turn on **Settings > Developer tools** first); `devel-su` asks for the developer password you set there. Removing the add-on (see Uninstall) always puts the phone back the way it was.

- **No sound, or only in some apps**: open **Equalizer** and switch it off; sound then plays untouched. If it stays silent, restart the sound with `systemctl --user restart pulseaudio` (as your normal user, no `devel-su`) or restart the phone.
- **The app says the equalizer is not loaded or asks for a restart**: restart the phone once.
- **Sound distorts**: lower the bass, the enhancer or the preamp, or pick the **Flat** preset.
- **Bluetooth calls buzz or are silent** (only with **Bluetooth HD voice** on): switch the call to the phone's speaker or earpiece, turn **Bluetooth HD voice** off in the app and restart the phone.
- **Music is too quiet or silent in app calls**: pull down the top menu during the call and move **Music during call** up (it is 100% at most: the music's normal volume).
- **Bluetooth music stutters or drops out**: set **Bluetooth music quality** to a lower level. If the headphones stop playing music, disconnect and reconnect them.
- **One Bluetooth speaker plays noise or sounds distorted**: while it plays, set **Quality for** that speaker to **Standard** in the app (or tap the "High quality on ..." notification). To have it known for good, add a line `name <its name> no sbc-xq` to `~/.config/sfeq/bt-quirks.conf`.
- **Others hear an echo in app calls on the loudspeaker**: turn on echo cancellation in the calling app's voice settings, or use headphones.
- **After removing the add-on**: restart the phone once, so Bluetooth calls and app calls go back to Sailfish's own setup.

## Uninstall

Long-press **Equalizer** in the app grid and tap the **X**, or in the Terminal: `devel-su pkcon remove sfeq`. Music keeps playing, without the equalizer. Your settings stay in `~/.config/sfeq`; delete that folder if you do not want them back after a reinstall.

## License

MIT, see [LICENSE](LICENSE). Not affiliated with Jolla.
