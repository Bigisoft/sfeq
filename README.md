# Equalizer - 10-band equalizer and sound enhancer for Sailfish OS

**Made for Jolla phones running Sailfish OS.** Tested on the Jolla Phone (2026) with Sailfish OS 5.2 and Android App Support (Android 15).

## What it does for you

Sailfish OS has no equalizer. This adds one for everything you listen to, in Sailfish apps and Android apps alike, on the phone's speaker and on wired or USB headphones.

- **Shape the sound by dragging a curve**: ten bands from deep bass (31 Hz) to air (16 kHz). Drag a dot up or down, or slide a finger across to reshape several at once.
- **Presets**: Flat, Bass boost, Treble boost, Vocal, Rock, Pop, Classical, Loudness, and your own Custom curve, which is kept when you try a preset.
- **Sound enhancer**, similar to the "Dolby" style options on other phones: wider stereo, richer bass on small speakers, and a loudness setting that makes quiet parts easier to hear. Modes for Music, Movie and Voice, or mix your own.
- **Speaker protection**: on the phone's own speaker, bass the speaker cannot play is filtered out and peaks are kept a little lower, so boosts never overdrive it. With headphones you get the full range. It switches on its own when you plug in or unplug.
- **Calls are never changed**, and nothing you hear is delayed.
- A hint warns you when strong boosts could distort loud songs, and fixes it with one tap.
- The app cover shows the preset and a mini curve, with an on/off button.

## Screenshot

<img src="docs/equalizer.jpg" width="260" alt="Equalizer with the response curve, presets and sound enhancer">
## Install

You need a Jolla phone with Sailfish OS 5.x and **Developer mode** turned on (Settings > Developer tools) with a root password set. Then, in the Terminal app:

```sh
cd ~/Downloads
curl -LO https://github.com/Bigisoft/sfeq/releases/latest/download/sfeq-aarch64.tar.gz
tar xzf sfeq-aarch64.tar.gz && chmod 700 sfeq
devel-su sh sfeq/install.sh "$PWD/sfeq"
```

`devel-su` asks for your root password. Then **restart the phone** (or, when no call is active, run `systemctl --user restart pulseaudio` without devel-su), so the sound service loads the equalizer. Open **Equalizer** from the app grid.

## How it works (technical)

Three parts: a LADSPA plugin that processes the audio inside PulseAudio, a small user service that routes streams and stores settings, and a Silica app.

### Plugin (`plugin/sfeq.c`, C, LADSPA label `sfeq`)

Loaded at sound service start by `config/zz-sfeq.pa` (installed in `/etc/pulse/default_sailfish.pa.d/`) as `module-ladspa-sink` `sink.sfeq`, with `sink.deep_buffer` as its master, so it sits in front of the normal media path and never touches the call path.

- Settings are not LADSPA control ports: the plugin mmaps `$HOME/.config/sfeq/bands`, 16 little-endian floats: `[0]` enabled, `[1]` preamp dB, `[2..11]` band gains dB, `[12]` stereo width, `[13]` bass enhancement, `[14]` loudness (0..1), `[15]` on speaker. Changes apply within one audio buffer, with no sink reload. A missing file means bypass.
- Chain: preamp, 10 RBJ peaking filters (31 Hz to 16 kHz, Q 1.41), bass enhancement (harmonics of the 40-150 Hz band, so small speakers suggest bass they cannot play), stereo widening (side signal above 200 Hz, bass stays centred), compressor with make-up gain, soft limiter.
- Speaker protection: a 4th-order Butterworth high-pass at 120 Hz after the bass enhancer, and the limiter ceiling lowered from 0 dB to about -1 dB.
- `plugin/test_host.c` runs the plugin on test tones off the phone.
- **Never unload `sink.sfeq` while PulseAudio runs**: on this PulseAudio build that crashes the sound service. Changes to the `.pa` file take effect at the next sound service start.

### Service (`daemon/`, Go, user unit `sfeq.service`)

- Exports `org.sfeq` at `/org/sfeq` on the session bus: `State()` returns the settings as JSON plus `active` (the sink is loaded) and `speaker` (the loudspeaker is the output); `Set(json)` clamps, stores (`~/.config/sfeq/settings.json`) and writes the band file in place.
- Moves media and game streams from `sink.deep_buffer` to `sink.sfeq` as they appear (PulseAudio subscribe events), leaving calls, alarms, ringtones and system sounds alone.
- Watches the active port of the primary output to tell speaker from headphones, wired, USB or line out, and updates the speaker flag.
- `config/sfeq-policy.conf` puts the equalizer's own output stream in the policy group `internal`, so Sailfish's audio policy does not cork or limit it; the streams going through it keep their normal handling.

### App (`app/qml/`, Silica, Qt 5.6)

The response curve is drawn on a `Canvas` from the same RBJ formulas the plugin uses, so what you see is what you hear. Presets and enhancer modes are chip rows; settings are sent to the service 80 ms after the last change.

### Requirements

- Sailfish OS 5.x on aarch64 with PulseAudio and the `sink.deep_buffer` / `sink.primary_output` sinks of current Jolla devices. Root (Developer mode).
- Android apps are covered through Android App Support, whose sound plays through the same sinks.

### Build from source

```sh
# plugin (any aarch64 glibc 2.28 cross compiler; zig shown)
zig cc -target aarch64-linux-gnu.2.28 -D_DEFAULT_SOURCE -shared -fPIC -O2 -o sfeq.so plugin/sfeq.c -lm
# service
cd daemon && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '-s -w' -o sfeq .
```

To install your build, put `sfeq.so`, `daemon/sfeq`, `config/sfeq.service`, `config/zz-sfeq.pa`, `config/sfeq-policy.conf`, `app/qml/*.qml`, `app/sfeq.desktop`, `app/icon.png` and `install.sh` in one folder, `chmod 700` it, copy it to the phone and run `install.sh` on it as above.

## Uninstall

As the user: `systemctl --user disable --now sfeq`. Then as root (`devel-su`):

```sh
rm /etc/pulse/default_sailfish.pa.d/zz-sfeq.pa /etc/pulse/xpolicy.conf.d/sfeq.conf /usr/local/lib64/ladspa/sfeq.so \
   /usr/local/bin/sfeq /usr/lib/systemd/user/sfeq.service \
   /usr/lib/systemd/user/post-user-session.target.wants/sfeq.service /usr/share/applications/sfeq.desktop
rm -r /usr/share/sfeq
```

Then restart the phone.

## License

MIT, see [LICENSE](LICENSE). Not affiliated with Jolla.
