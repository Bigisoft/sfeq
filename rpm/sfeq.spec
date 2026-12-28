# Packs prebuilt aarch64 binaries: no stripping, no debuginfo, no automatic
# dependency scan (the service is static Go, the plugin needs only glibc
# 2.28 and libm).
%global debug_package %{nil}
%global __os_install_post %{nil}
%global _build_id_links none
%define _binary_payload w6.xzdio
AutoReqProv: no

Name:       sfeq
Version:    %{?ver}%{!?ver:0.0.0}
Release:    1
Summary:    Equalizer: 10-band equalizer and sound enhancer for all apps
# the sound server module is under PulseAudio's own licence, the rest is MIT
License:    MIT and LGPLv2+
URL:        https://github.com/Bigisoft/sfeq
# tested with PulseAudio 17 (Sailfish OS 5); older ones handle filter sinks
# differently when an output goes away
Requires:   pulseaudio >= 17
Requires:   sailfishsilica-qt5
Requires:   libsailfishapp-launcher
Requires:   systemd
Requires:   util-linux
Requires:   nemo-qml-plugin-configuration-qt5
Requires:   python3-base
Requires:   glib2
Requires:   dconf
Requires(post): oneshot

%description
Equalizer adds a system-wide 10-band equalizer and a sound enhancer (wider
stereo, richer bass, loudness) to Sailfish OS, for Sailfish and Android
apps, with speaker protection on the phone's own speaker and optional
protection on Bluetooth. A LADSPA plugin processes the audio inside
PulseAudio, a user service routes the streams and keeps the settings, and
the Silica app sets them. The equalizer never changes calls. Also: better
audio for app calls (Discord and others), optional Bluetooth HD voice for
calls and a higher Bluetooth music quality. Made for Jolla phones.

%install
rm -rf %{buildroot}
install -D -m 755 %{_sourcedir}/sfeq %{buildroot}/usr/bin/sfeq
install -D -m 755 %{_sourcedir}/sfeq.so %{buildroot}/usr/lib64/ladspa/sfeq-%{pluginrev}.so
ln -s sfeq-%{pluginrev}.so %{buildroot}/usr/lib64/ladspa/sfeq.so
install -D -m 755 %{_sourcedir}/module-sfeq-guard.so %{buildroot}/usr/lib64/pulse-17.0/modules/module-sfeq-guard.so
install -D -m 644 %{_sourcedir}/COPYING.guard %{buildroot}/usr/share/licenses/sfeq/COPYING.module-sfeq-guard
install -D -m 755 %{_sourcedir}/sfeq-session %{buildroot}/usr/libexec/sfeq/sfeq-session
install -D -m 644 %{_sourcedir}/sfeq.service %{buildroot}/usr/lib/systemd/user/sfeq.service
install -D -m 644 %{_sourcedir}/sfeq-restart-sound.service %{buildroot}/usr/lib/systemd/user/sfeq-restart-sound.service
install -D -m 755 %{_sourcedir}/sfeq-bt-forget %{buildroot}/usr/libexec/sfeq/sfeq-bt-forget
install -D -m 644 %{_sourcedir}/sfeq-bt-forget.path %{buildroot}/usr/lib/systemd/system/sfeq-bt-forget.path
install -D -m 644 %{_sourcedir}/sfeq-bt-forget.service %{buildroot}/usr/lib/systemd/system/sfeq-bt-forget.service
install -D -m 644 %{_sourcedir}/sfeq-route-check.path %{buildroot}/usr/lib/systemd/system/sfeq-route-check.path
install -D -m 644 %{_sourcedir}/sfeq-route-check.service %{buildroot}/usr/lib/systemd/system/sfeq-route-check.service
# always on, as links of the package: without the check there must be no rule
install -d %{buildroot}/usr/lib/systemd/system/multi-user.target.wants
ln -s ../sfeq-route-check.path ../sfeq-route-check.service %{buildroot}/usr/lib/systemd/system/multi-user.target.wants/
install -D -m 644 %{_sourcedir}/sfeq-tmpfiles.conf %{buildroot}/usr/lib/tmpfiles.d/sfeq.conf
install -D -m 644 %{_sourcedir}/zz-sfeq.pa %{buildroot}/etc/pulse/default_sailfish.pa.d/zz-sfeq.pa
install -D -m 644 %{_sourcedir}/sfeq-policy.conf %{buildroot}/etc/pulse/xpolicy.conf.d/sfeq.conf
install -D -m 644 %{_sourcedir}/zz-sfeq-voip.conf %{buildroot}/etc/pulse/xpolicy.conf.d/zz-sfeq-voip.conf
# leads nowhere until the root helper writes the rule that starts music on the
# equalizer. Only a link, and only in this package: an older version or none
# has no such rule, whatever is left in /var/lib/sfeq
ln -s /var/lib/sfeq/route.conf %{buildroot}/etc/pulse/xpolicy.conf.d/zz-sfeq-route.conf
# leads nowhere until HD voice is switched on: then the phone's own line is used
ln -s /var/lib/sfeq/bluez5-hdvoice.pa %{buildroot}/etc/pulse/bluez5_discover_custom.pa
install -D -m 644 %{_sourcedir}/bt-quirks.conf %{buildroot}/usr/share/sfeq/bt-quirks.conf
install -D -m 644 %{_sourcedir}/CallMusicSlider.qml %{buildroot}/usr/share/sfeq/topmenu/CallMusicSlider.qml
install -D -m 644 %{_sourcedir}/sfeq.json %{buildroot}/usr/share/jolla-settings/entries/sfeq.json
install -D -m 755 %{_sourcedir}/sfeq-topmenu %{buildroot}/usr/lib/oneshot.d/sfeq-topmenu
install -d -m 755 %{buildroot}/var/lib/sfeq
install -d %{buildroot}/usr/share/sfeq/qml
install -m 644 %{_sourcedir}/qml/*.qml %{buildroot}/usr/share/sfeq/qml/
install -m 644 %{_sourcedir}/icon.png %{buildroot}/usr/share/sfeq/icon.png
install -D -m 644 %{_sourcedir}/sfeq.desktop %{buildroot}/usr/share/applications/sfeq.desktop
install -D -m 755 %{_sourcedir}/sfupdate-check %{buildroot}/usr/libexec/%{name}/sfupdate-check
install -D -m 644 %{_sourcedir}/%{name}-update.service %{buildroot}/usr/lib/systemd/user/%{name}-update.service
install -D -m 644 %{_sourcedir}/%{name}-update.timer %{buildroot}/usr/lib/systemd/user/%{name}-update.timer
install -D -m 644 %{_sourcedir}/%{name}.repo %{buildroot}/usr/share/sfupdate/repos.d/%{name}

%pre
# first package install over an older script install: remove the copies no
# package owns. The service keeps running from the deleted binary until
# %%post restarts it, and the running sound service keeps the deleted
# plugin mapped; its next start loads the plugin from /usr/lib64/ladspa.
# The files at the package's own paths are taken over by the package.
if [ "$1" -eq 1 ]; then
    rm -f /usr/lib/systemd/user/post-user-session.target.wants/sfeq.service \
          /usr/local/bin/sfeq /usr/local/lib64/ladspa/sfeq.so
    rmdir /usr/local/lib64/ladspa 2>/dev/null || :
fi
# The running sound service keeps the app-call routing file it read when it
# started and cannot be asked for it: note which version is being replaced
# ("-": none), so the service can tell what is in use. In /run, so it goes
# away with a restart of the phone.
f=/etc/pulse/xpolicy.conf.d/zz-sfeq-voip.conf
mkdir -p /run/sfeq 2>/dev/null || :
if [ -f "$f" ]; then
    echo "$(stat -c %%Z "$f") $(sha256sum "$f" | cut -d' ' -f1) $f" >> /run/sfeq/replaced 2>/dev/null || :
elif [ ! -e /run/sfeq/replaced ]; then
    echo "0 - $f" >> /run/sfeq/replaced 2>/dev/null || :
fi
exit 0

%post
# the helper that makes BlueZ forget a format that froze a device: enabled
# once, so it stays off if it was switched off later. Before the service,
# which asks it. BlueZ itself is never restarted.
systemd-tmpfiles --create /usr/lib/tmpfiles.d/sfeq.conf >/dev/null 2>&1 || :
systemctl daemon-reload >/dev/null 2>&1 || :
if [ ! -e /var/lib/sfeq/bt-forget-added ]; then
    if systemctl enable sfeq-bt-forget.path >/dev/null 2>&1; then
        touch /var/lib/sfeq/bt-forget-added
    fi
    systemctl start sfeq-bt-forget.path >/dev/null 2>&1 || :
else
    # one that failed is not started by try-restart; one that is off stays off
    if systemctl -q is-failed sfeq-bt-forget.path 2>/dev/null; then
        systemctl reset-failed sfeq-bt-forget.path sfeq-bt-forget.service >/dev/null 2>&1 || :
        systemctl start sfeq-bt-forget.path >/dev/null 2>&1 || :
    else
        systemctl try-restart sfeq-bt-forget.path >/dev/null 2>&1 || :
    fi
fi
# the rule for where music starts: is it still right, now and later
systemctl start sfeq-route-check.path >/dev/null 2>&1 || :
/usr/libexec/sfeq/sfeq-bt-forget check-route >/dev/null 2>&1 || :
# daily update check: enabled for every user, started in the running session
# (it also takes away an update notice right after the update is installed)
systemctl --global enable %{name}-update.timer >/dev/null 2>&1 || :
if loginctl list-sessions 2>/dev/null | grep -q seat0; then
    systemctl-user daemon-reload >/dev/null 2>&1 || :
    systemctl-user start %{name}-update.timer >/dev/null 2>&1 || :
    systemctl-user start --no-block %{name}-update.service >/dev/null 2>&1 || :
fi
# The user service is enabled through /etc (not a wants link in the
# package), so it can be switched off like any service. In a running
# session it starts at once and loads the equalizer into the running sound
# service; no restart. On upgrade it restarts with the new version and, if
# the plugin changed, loads the new one beside the old one (it has another
# file name) and moves the streams over.
if [ "$1" -eq 1 ]; then
    systemctl --global enable sfeq.service >/dev/null 2>&1 || :
    /usr/libexec/sfeq/sfeq-session start
else
    /usr/libexec/sfeq/sfeq-session restart
fi
# "Music during call" top menu slider: a per-user dconf setting, so it is
# written by the user, not by root: now if a session runs, else at the next
# login. Once per phone (also for an update from a version without it); if
# the user removes the slider later it stays removed across updates.
if [ ! -e /var/lib/sfeq/topmenu-added ]; then
    add-oneshot --all-users --now sfeq-topmenu >/dev/null 2>&1 || :
    touch /var/lib/sfeq/topmenu-added
fi
exit 0

%preun
# the rule for where music starts goes before the outputs it is for: always
# when the package goes, and when a version without them takes its place
if [ "$1" -eq 0 ] || ! grep -qs '^load-module module-remap-sink sink_name=sink.sfeq_last .*sfeq.route=true' /etc/pulse/default_sailfish.pa.d/zz-sfeq.pa; then
    systemctl stop sfeq-bt-forget.path sfeq-bt-forget.service >/dev/null 2>&1 || :
    rm -f /var/lib/sfeq/route.conf
    [ "$1" -eq 0 ] || ! systemctl -q is-enabled sfeq-bt-forget.path 2>/dev/null || systemctl start sfeq-bt-forget.path >/dev/null 2>&1 || :
fi
if [ "$1" -eq 0 ]; then
    systemctl stop sfeq-route-check.path >/dev/null 2>&1 || :
    systemctl disable --now sfeq-bt-forget.path >/dev/null 2>&1 || :
    rm -f /var/lib/sfeq/bt-forget-added
    rm -rf /run/sfeq/forget /run/sfeq/forgot
fi
if [ "$1" -eq 0 ]; then
    if loginctl list-sessions 2>/dev/null | grep -q seat0; then
        systemctl-user stop %{name}-update.timer %{name}-update.service >/dev/null 2>&1 || :
    fi
    systemctl --global disable %{name}-update.timer >/dev/null 2>&1 || :
fi
# erase: note the version of the app-call routing file going away (see %%pre)
if [ "$1" -eq 0 ]; then
    f=/etc/pulse/xpolicy.conf.d/zz-sfeq-voip.conf
    mkdir -p /run/sfeq 2>/dev/null || :
    [ ! -f "$f" ] || echo "$(stat -c %%Z "$f") $(sha256sum "$f" | cut -d' ' -f1) $f" >> /run/sfeq/replaced 2>/dev/null || :
fi
# erase: stop the service and move the streams that play through the
# equalizer back to the normal output; where the policy starts music on it,
# it passes the sound on unchanged. The equalizer sink is never unloaded live
# and is gone after the next start of the sound service.
if [ "$1" -eq 0 ]; then
    /usr/libexec/sfeq/sfeq-session stop
    systemctl --global disable sfeq.service >/dev/null 2>&1 || :
    # take the slider out of each user's top menu, as that user, and drop
    # a run of the job that is still waiting for a login
    for u in $(getent group users | cut -d: -f4 | tr ',' ' '); do
        su -l "$u" -c '/usr/lib/oneshot.d/sfeq-topmenu remove' >/dev/null 2>&1 || :
    done
    rm -f /etc/oneshot.d/*/sfeq-topmenu /var/lib/sfeq/topmenu-added
fi
exit 0

%postun
systemctl daemon-reload >/dev/null 2>&1 || :
# a version without the sound server module took its place (here, not in %%preun: the
# file is still there then): nobody would unload
# it then (else the service does, also when the package goes)
if [ "$1" -ne 0 ] && [ ! -e /usr/lib64/pulse-17.0/modules/module-sfeq-guard.so ]; then
    for d in /run/user/[0-9]*; do
        [ -S "$d/pulse/native" ] || continue
        u=$(getent passwd "${d##*/}" | cut -d: -f1)
        h=$(getent passwd "${d##*/}" | cut -d: -f6)
        [ -n "$u" ] && [ -n "$h" ] || continue
        runuser -u "$u" -- env HOME="$h" XDG_RUNTIME_DIR="$d" pactl unload-module module-sfeq-guard </dev/null >/dev/null 2>&1 || :
        runuser -u "$u" -- rm -f "$h/.config/sfeq/guard.json" </dev/null >/dev/null 2>&1 || :
    done
fi
# erase: no Bluetooth HD voice at the next start of the sound service (the
# running one keeps its setting until then). The app-call
# routing and the link bluez5_discover_custom.pa are package files
# and are already gone.
if [ "$1" -eq 0 ]; then
    rm -f /var/lib/sfeq/route.conf /var/lib/sfeq/bluez5-hdvoice.pa
    # as the user: a folder there may be a link to somewhere else
    for h in /home/*; do
        [ -d "$h" ] && [ ! -L "$h" ] || continue
        u=$(stat -c %%U "$h")
        case "$u" in ''|root|UNKNOWN) continue ;; esac
        runuser -u "$u" -- rm -f "$h/.config/sfeq/route-failed" "$h/.config/sfeq/guard.json" "$h/.config/sfeq/hdvoice" "$h/.cache/sfeq/service.log" </dev/null >/dev/null 2>&1 || :
    done
    echo "$(date +%%s) - /etc/pulse/xpolicy.conf.d/zz-sfeq-voip.conf" >> /run/sfeq/replaced 2>/dev/null || :
fi
exit 0

%files
%dir /usr/libexec/%{name}
/usr/libexec/%{name}/sfupdate-check
/usr/libexec/%{name}/sfeq-session
/usr/libexec/%{name}/sfeq-bt-forget
/usr/lib/systemd/system/sfeq-bt-forget.path
/usr/lib/systemd/system/sfeq-bt-forget.service
/usr/lib/systemd/system/sfeq-route-check.path
/usr/lib/systemd/system/sfeq-route-check.service
/usr/lib/systemd/system/multi-user.target.wants/sfeq-route-check.path
/usr/lib/systemd/system/multi-user.target.wants/sfeq-route-check.service
/usr/lib/tmpfiles.d/sfeq.conf
/usr/lib/systemd/user/%{name}-update.service
/usr/lib/systemd/user/%{name}-update.timer
%dir /usr/share/sfupdate
%dir /usr/share/sfupdate/repos.d
/usr/share/sfupdate/repos.d/%{name}
%defattr(-,root,root,-)
/usr/bin/sfeq
%dir /usr/lib64/ladspa
/usr/lib64/ladspa/sfeq.so
/usr/lib64/ladspa/sfeq-%{pluginrev}.so
/usr/lib64/pulse-17.0/modules/module-sfeq-guard.so
%dir /usr/share/licenses/sfeq
%license /usr/share/licenses/sfeq/COPYING.module-sfeq-guard
/usr/lib/systemd/user/sfeq.service
/usr/lib/systemd/user/sfeq-restart-sound.service
/etc/pulse/default_sailfish.pa.d/zz-sfeq.pa
/etc/pulse/xpolicy.conf.d/sfeq.conf
/etc/pulse/xpolicy.conf.d/zz-sfeq-voip.conf
/etc/pulse/xpolicy.conf.d/zz-sfeq-route.conf
/etc/pulse/bluez5_discover_custom.pa
/usr/share/sfeq
/usr/share/applications/sfeq.desktop
/usr/share/jolla-settings/entries/sfeq.json
/usr/lib/oneshot.d/sfeq-topmenu
%dir /var/lib/sfeq
