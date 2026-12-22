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
License:    MIT
URL:        https://github.com/Bigisoft/sfeq
# tested with PulseAudio 17 (Sailfish OS 5); older ones handle filter sinks
# differently when an output goes away
Requires:   pulseaudio >= 17
Requires:   sailfishsilica-qt5
Requires:   libsailfishapp-launcher
Requires:   systemd
Requires:   util-linux

%description
Equalizer adds a system-wide 10-band equalizer and a sound enhancer (wider
stereo, richer bass, loudness) to Sailfish OS, for Sailfish and Android
apps, with speaker protection on the phone's own speaker. A LADSPA plugin
processes the audio inside PulseAudio, a user service routes the streams
and keeps the settings, and the Silica app sets them. Calls are never
changed. Made for Jolla phones.

%install
rm -rf %{buildroot}
install -D -m 755 %{_sourcedir}/sfeq %{buildroot}/usr/bin/sfeq
install -D -m 755 %{_sourcedir}/sfeq.so %{buildroot}/usr/lib64/ladspa/sfeq.so
install -D -m 755 %{_sourcedir}/sfeq-session %{buildroot}/usr/libexec/sfeq/sfeq-session
install -D -m 644 %{_sourcedir}/sfeq.service %{buildroot}/usr/lib/systemd/user/sfeq.service
install -D -m 644 %{_sourcedir}/zz-sfeq.pa %{buildroot}/etc/pulse/default_sailfish.pa.d/zz-sfeq.pa
install -D -m 644 %{_sourcedir}/sfeq-policy.conf %{buildroot}/etc/pulse/xpolicy.conf.d/sfeq.conf
install -d %{buildroot}/usr/share/sfeq/qml
install -m 644 %{_sourcedir}/qml/*.qml %{buildroot}/usr/share/sfeq/qml/
install -m 644 %{_sourcedir}/icon.png %{buildroot}/usr/share/sfeq/icon.png
install -D -m 644 %{_sourcedir}/sfeq.desktop %{buildroot}/usr/share/applications/sfeq.desktop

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
exit 0

%post
# The user service is enabled through /etc (not a wants link in the
# package), so it can be switched off like any service. In a running
# session it starts at once and loads the equalizer into the running sound
# service; no restart. On upgrade it restarts with the new version; a new
# plugin takes effect at the next start of the sound service (the running
# one keeps the old copy mapped).
if [ "$1" -eq 1 ]; then
    systemctl --global enable sfeq.service >/dev/null 2>&1 || :
    /usr/libexec/sfeq/sfeq-session start
else
    /usr/libexec/sfeq/sfeq-session restart
fi
exit 0

%preun
# erase: stop the service and move the streams that play through the
# equalizer back to the normal output. The idle equalizer sink is never
# unloaded live and is gone after the next restart of the phone.
if [ "$1" -eq 0 ]; then
    /usr/libexec/sfeq/sfeq-session stop
    systemctl --global disable sfeq.service >/dev/null 2>&1 || :
fi
exit 0

%files
%defattr(-,root,root,-)
/usr/bin/sfeq
%dir /usr/lib64/ladspa
/usr/lib64/ladspa/sfeq.so
/usr/libexec/sfeq
/usr/lib/systemd/user/sfeq.service
/etc/pulse/default_sailfish.pa.d/zz-sfeq.pa
/etc/pulse/xpolicy.conf.d/sfeq.conf
/usr/share/sfeq
/usr/share/applications/sfeq.desktop
