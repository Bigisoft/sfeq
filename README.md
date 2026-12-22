# Equalizer - 10-band equalizer and sound enhancer for Sailfish OS

**Made for Jolla phones running Sailfish OS.** Tested on the Jolla Phone (2026) with Sailfish OS 5.2 and Android App Support (Android 15).

## What it does for you

Sailfish OS has no equalizer. This adds one for everything you listen to, in Sailfish apps and Android apps alike, on the phone's speaker, on wired or USB headphones and on Bluetooth headphones.

- **Shape the sound by dragging a curve**: ten bands from deep bass (31 Hz) to air (16 kHz). Drag a dot up or down, or slide a finger across to reshape several at once.
- **Presets**: Flat, Bass boost, Treble boost, Vocal, Rock, Pop, Classical, Loudness, and your own Custom curve, which is kept when you try a preset.
- **Sound enhancer**, similar to the "Dolby" style options on other phones: wider stereo, richer bass on small speakers, and a loudness setting that makes quiet parts easier to hear. Modes for Music, Movie and Voice, or mix your own.
- **Bluetooth headphones too**: when Bluetooth headphones connect, the equalizer follows the sound to them, and back to the phone when they disconnect.
- **Speaker protection** (a switch, on by default): keeps the phone's own speaker from being damaged. Bass the speaker cannot play is filtered out and peaks are kept a little lower, so boosts never overdrive it. Turning it off shows a warning that the speaker can be damaged. Wired and Bluetooth headphones always get the full range. It switches on its own when you plug in or unplug.
- **Calls are never changed**, and nothing you hear is delayed.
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

- Settings are not LADSPA control ports: the plugin mmaps `$HOME/.config/sfeq/bands`, 16 little-endian floats: `[0]` enabled, `[1]` preamp dB, `[2..11]` band gains dB, `[12]` stereo width, `[13]` bass enhancement, `[14]` loudness (0..1), `[15]` on speaker. Changes apply within one audio buffer, with no sink reload. A missing file means bypass.
- Chain: preamp, 10 RBJ peaking filters (31 Hz to 16 kHz, Q 1.41), bass enhancement (harmonics of the 40-150 Hz band, so small speakers suggest bass they cannot play), stereo widening (side signal above 200 Hz, bass stays centred), compressor with make-up gain, soft limiter.
- Speaker protection: a 4th-order Butterworth high-pass at 120 Hz after the bass enhancer, and the limiter ceiling lowered from 0 dB to about -1 dB. Applied when the speaker flag `[15]` is set: the loudspeaker is the output and the user has not turned the protection off (`noSpeakerProtect` in the settings).
- **Never unload `sink.sfeq` while PulseAudio runs**: on this PulseAudio build that crashes the sound service. Changes to the `.pa` file and a replaced plugin take effect at the next sound service start; the running one keeps the copy it loaded.

### Service (`daemon/`, Go, `/usr/bin/sfeq`, user unit `sfeq.service`)

- **Never loads an equalizer into a sound service that has not read the policy rule.** The policy module reads `xpolicy.conf.d/sfeq.conf` only at its start. Without the rule, the equalizer's own stream lands in the policy group `othermedia`; on the next route change (headphones, Bluetooth, a call) the policy detaches all streams of routed groups, the equalizer's stream first, then calls `pa_sink_input_start_move` on a stream still attached to the now detached filter sink, which can silence or crash the sound service (users saw audio disappear until PulseAudio was restarted). So after a fresh install nothing is loaded live: the app asks for one restart of the phone (the inode change time of the policy file against the sound service's `pid` file tells whether it has been read).
- If `sink.sfeq` is missing although the rule has been read (the `.pa` load failed, for example on a device without `sink.deep_buffer`), the service loads it once per run of the sound service, on `sink.deep_buffer` or the detected main output.
- **Bluetooth:** `sink.sfeq` stays on the phone output for good. For each Bluetooth sink the service loads a second instance, `sink.sfeq_bt_<device>`, with that sink as master and the same plugin and stream name (so the policy rule applies). When the Bluetooth sink goes away, PulseAudio does not rescue filter streams (`pa_sink_move_streams_to_default_sink` skips streams with an `origin_sink`), it kills that filter's stream, and `module-ladspa-sink` unloads itself: by design for the Bluetooth instance, which is why the main one is never put on a Bluetooth sink. Both instances read the same settings file.

- Exports `org.sfeq` at `/org/sfeq` on the session bus: `State()` returns the settings as JSON plus `active` (the sink is loaded) and `speaker` (the loudspeaker is the output); `Set(json)` clamps, stores (`~/.config/sfeq/settings.json`) and writes the band file in place.
- Moves media and game streams that the policy puts on `sink.deep_buffer` or on a Bluetooth sink (`bluez_sink.*`) to `sink.sfeq` as they appear (PulseAudio subscribe events), leaving calls, alarms, ringtones and system sounds alone. Streams on a Bluetooth sink go to that sink's own equalizer instance (see above).
- Watches the active port of the primary output to tell speaker from headphones, wired, USB or line out, and updates the speaker flag. While a Bluetooth equalizer instance exists the flag is off: the primary output's port stays on the speaker then, and both instances share the settings file, so the headphones' bass would otherwise be high-passed.
- `config/sfeq-policy.conf` (installed as `/etc/pulse/xpolicy.conf.d/sfeq.conf`) puts the equalizer's own output stream in the policy group `internal`, so Sailfish's audio policy does not cork or limit it; the streams going through it keep their normal handling. The policy reads it at sound service start, so after a fresh install it applies from the next restart of the phone.

### App (`app/qml/`, Silica, Qt 5.6)

The response curve is drawn on a `Canvas` from the same RBJ formulas the plugin uses, so what you see is what you hear. Presets and enhancer modes are chip rows; settings are sent to the service 80 ms after the last change.

### Requirements

- Sailfish OS 5.x on aarch64 with PulseAudio 17. The `.pa` file attaches the equalizer to `sink.deep_buffer`, the main media output of current Jolla devices. On a device without it, that load fails harmlessly (`.nofail`) and the service loads the equalizer once on the detected main output instead: `sink.primary_output` or `sink.primary` if present, else the first droid sink that is not a special-purpose one (fast, low latency, VoIP, raw, offload, MMAP, haptic, call, USB). If there is none, the app says the phone is not supported and the sound is left unchanged. The output the equalizer plays on is read back from the sink's `device.master_device`, so the service never assumes the name.
- Android apps are covered through Android App Support, whose sound plays through the same sinks.

### Packaging and building from source

Equalizer is an RPM (`rpm/sfeq.spec`) built by GitHub Actions (`.github/workflows/rpm.yml`): a pushed version tag builds the plugin for glibc 2.28 with zig (`zig cc -target aarch64-linux-gnu.2.28 -D_DEFAULT_SOURCE -shared -fPIC -O2 -o sfeq.so plugin/sfeq.c -lm`), cross-compiles the service (`CGO_ENABLED=0 GOOS=linux GOARCH=arm64`) and runs `rpmbuild --target aarch64` on Ubuntu, then attaches the RPM to the release.

The package installs `/usr/bin/sfeq`, `/usr/lib64/ladspa/sfeq.so`, `/usr/lib/systemd/user/sfeq.service` (enabled for all users with `systemctl --global enable` in `%post`, so it can be switched off like any service), `zz-sfeq.pa`, the policy file, the app under `/usr/share/sfeq` and its desktop file, and `/usr/libexec/sfeq/sfeq-session`, which the package scripts use to run the user-side steps in each running session. None of the scripts restarts the sound service, and all of them do nothing when no session runs (as during an OS update):

- **Install:** (re)starts the service. On a fresh install the equalizer starts at the next restart of the phone (see above). Installing over an older script install removes its copies in `/usr/local` and its wants link and keeps your settings; the old sink keeps playing until the next restart, which loads the plugin from the new path.
- **Update:** restarts the service with the new version.
- **Uninstall:** stops the service, moves the streams playing through an equalizer to the output it plays on (`sfeq --release`, from each sink's `device.master_device`) so nothing goes silent, and disables the service. The idle sinks stay loaded until the next restart of the phone or until their Bluetooth sink goes away.

To build locally on Linux, install `rpm`, Go and zig, then follow the steps in the workflow file.

## Update notices

Once a day the phone asks GitHub whether a newer version of this add-on is out. If there is one, you get a notification and a line at the top of the app; tap it to open the download page, then install the new RPM as before. Nothing is downloaded or installed on its own, and the notice goes away once the update is installed. Turn it off with the **Check for updates** switch at the bottom of the app, or in a terminal on the phone with `dconf write /apps/sfupdate/enabled false` (this turns it off for all add-ons from the same author; `dconf reset /apps/sfupdate/enabled` turns it back on).

Technical: the user timer `sfeq-update.timer` (enabled for all users with `systemctl --global enable`, runs 10 minutes after the session starts and then hourly) runs `/usr/libexec/sfeq/sfupdate-check`. Each add-on registers itself in `/usr/share/sfupdate/repos.d/sfeq` and ships its own copy of the script; the first run of a day checks every registered add-on in one go (`https://api.github.com/repos/<repo>/releases/latest`, no account or token, so only public repositories), the others find it done (state and lock in `~/.cache/sfupdate`). A newer version is kept in dconf `/apps/sfupdate/available/<package>` for the apps and announced once per version with a notification whose tap action opens the release page in the browser. On every run, and right after an install, notices for versions now installed are withdrawn.

## Uninstall

Long-press **Equalizer** in the app grid and tap the **X**, or in the Terminal: `devel-su pkcon remove sfeq`. Music keeps playing, without the equalizer. Your settings stay in `~/.config/sfeq`; delete that folder if you do not want them back after a reinstall.

## License

MIT, see [LICENSE](LICENSE). Not affiliated with Jolla.
