import QtQuick 2.6
import Sailfish.Silica 1.0
import Nemo.Configuration 1.0
import Nemo.DBus 2.0

ApplicationWindow {
    id: app
    ConfigurationValue { id: checksValue; key: "/apps/sfupdate/enabled"; defaultValue: true }
    ConfigurationValue { id: availableValue; key: "/apps/sfupdate/available/sfeq"; defaultValue: "" }
    readonly property bool updateChecks: checksValue.value !== false
    // the newer version to tell about, "": none
    readonly property string newVersion: updateChecks && availableValue.value ? availableValue.value : ""
    function setUpdateChecks(on) { checksValue.value = on }

    property bool eqOn: false
    property real preamp: 0
    property var gains: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    property string preset: "flat"
    property var custom: null
    property bool eqLoaded: true
    property bool loaded: false
    property bool serviceUp: false
    property bool unsupported: false
    property bool needsRestart: false
    // how many restarts of the sound are left for the equalizer itself and
    // for where music starts, 0: none would change that
    property int soundSteps: 0
    property bool oldPlugin: false
    property string callRules: ""
    // the phone's sound system did not accept the equalizer's stream as
    // expected: the service leaves the music alone (compatibility mode)
    property bool compat: false
    property bool onSpeaker: true
    property bool onBluetooth: false
    property bool btProtect: true
    property bool hdVoice: false
    property bool hdVoicePending: false
    property bool hdVoiceRefused: false
    property bool hdVoiceMissing: false
    // the settings were read from the service: only then may they be sent
    property bool settingsOk: false
    property bool appCall: false
    property int callMusicLevel: -1
    // the slider for it is being dragged: do not move it meanwhile
    property bool callMusicDragging: false
    // microphone in app calls: "" the phone's, "headset" the headphones'
    property string appCallMic: ""
    // the connected Bluetooth music device from the service, or null:
    // { addr, name, codecNow, kbps, level, later, choice, reason, slowRadio,
    //   levels: [{ id, kbps, state }] }, the levels it can be asked for;
    // level: the one that plays or that the user tapped; later: the same one
    // while it waits for a pause of the music
    property var btDev: null
    // the service does not know this sound system: "phone", it only works on the
    // phone's own output, or "nothing"
    property string limited: ""
    property bool limitedNow: false // only until the phone starts again
    // connected devices no sound can go to: { addr, name }
    property var btSilent: []
    // the last of them, for some minutes after it went: it has to be
    // disconnected before the sound can be restarted, and the button must
    // still be there then
    property var wasSilent: null
    // a restart of the sound is advised, before Bluetooth devices go silent
    property bool soundAdvice: false
    // since when the sound service and the equalizer's run: both start anew
    // when the sound is restarted
    property real soundSince: 0
    property real serviceSince: 0
    property bool restartingSound: false
    property bool restartAsked: false // no answer yet
    property var restartFrom: [0, 0]
    property bool restartSilent: false // a device had no sound then
    property string restartRefused: "" // why the sound was not restarted
    property real stereoWidth: 0
    property real bass: 0
    property real loudness: 0
    property string enhancer: "off"

    // Every output keeps its own sound. The settings above are those of the
    // one in use: its key ("speaker", "wired" or a Bluetooth address).
    property string output: ""
    // all of them from the service: { key, kind, name, connected, and the
    // battery (a list of { part, level }, only when it is known), and the
    // sound: preamp, gains, preset, custom, width, bass, loudness, enhancer,
    // noBtProtect }
    property var outputs: []
    readonly property var otherKeys: outputs.map(function (o) { return o.key }).filter(function (k) { return k !== output })

    readonly property var enhancerIds: ["off", "music", "movie", "voice", "custom"]
    readonly property var enhancerNames: ["Off", "Music", "Movie", "Voice", "Custom"]
    // on the first page; the enhancer's own page has the settings below
    readonly property var enhancerHints: ({
        "off": "Sound as recorded.",
        "music": "Wider stereo, fuller bass and a little extra loudness.",
        "movie": "Big and wide, with deep bass and clearer dialogue at low volume.",
        "voice": "Keeps speech clear and even, for podcasts and audiobooks.",
        "custom": "Your own mix of the three settings under Adjust."
    })
    readonly property var enhancerPresets: ({
        "off":   [0, 0, 0],
        "music": [35, 40, 30],
        "movie": [60, 50, 50],
        "voice": [0, 0, 60]
    })

    readonly property var bandNames: ["31 Hz", "62 Hz", "125 Hz", "250 Hz", "500 Hz", "1 kHz", "2 kHz", "4 kHz", "8 kHz", "16 kHz"]
    readonly property var presetIds: ["flat", "bass", "treble", "vocal", "rock", "pop", "classical", "loudness", "custom"]
    readonly property var presetNames: ["Flat", "Bass boost", "Treble boost", "Vocal", "Rock", "Pop", "Classical", "Loudness", "Custom"]
    readonly property var presets: ({
        "flat":      [0, 0, 0, 0, 0, 0, 0, 0, 0, 0],
        "bass":      [6, 5, 4, 2, 0, 0, 0, 0, 0, 0],
        "treble":    [0, 0, 0, 0, 0, 0, 2, 4, 5, 6],
        "vocal":     [-2, -2, -1, 1, 3, 3, 2, 1, 0, -1],
        "rock":      [4, 3, 2, 0, -1, -1, 1, 2, 3, 4],
        "pop":       [-1, 1, 3, 4, 3, 0, -1, -1, 1, 1],
        "classical": [3, 2, 1, 0, 0, 0, -1, 1, 2, 3],
        "loudness":  [5, 4, 2, 0, -1, -1, 0, 2, 4, 5]
    })

    readonly property real maxBoost: {
        var m = 0
        for (var i = 0; i < gains.length; i++) m = Math.max(m, gains[i])
        return m
    }
    // more than 3 dB above full scale before the limiter: worth a hint
    readonly property bool needsHeadroom: eqOn && maxBoost + preamp > 3
    readonly property string presetName: presetNames[Math.max(0, presetIds.indexOf(preset))]

    // What is wrong right now, the most important first: the header shows the
    // title of the first one, its own page the texts of all. "name" is a
    // device's, in front of the title and cut when it is too long.
    readonly property var problems: {
        if (!loaded)
            return []
        if (restartingSound)
            return [{ "title": "Restarting the sound", "error": false,
                      "text": "The music stops for a few seconds. Press play again afterwards." }]
        if (!serviceUp)
            return [{ "title": "The equalizer service is not running.", "text": "", "error": true }]
        var p = []
        if (!eqLoaded)
            p.push(unsupported ? { "title": "Not supported", "error": true,
                                   "text": "This phone is not supported: the equalizer could not find the phone's sound output, so your sound stays unchanged." }
                 : needsRestart && soundSteps > 0
                                 ? { "title": "Not loaded yet", "error": true, "restart": true,
                                    "text": "This phone's sound system has to read the equalizer's settings first, and does that only when it starts. Restart the sound; your settings are kept and apply from then on." }
                 // the sound was restarted and it did not help
                 : needsRestart ? { "title": "Restart the phone once", "error": true,
                                    "text": "This phone's sound system has to read the equalizer's settings first, and does that only when it starts. Restart the phone once; your settings are kept and apply from then on." }
                 : soundSteps > 0 ? { "title": "Not loaded yet", "error": true, "restart": true,
                                    "text": "The equalizer is not loaded yet. If this stays, restart the sound." }
                                : { "title": "Not loaded yet", "error": true,
                                    "text": "The equalizer is not loaded yet. If this stays, it starts with the next restart of the phone." })
        else if (compat)
            p.push({ "title": "Paused on this phone", "error": false,
                     "text": "The equalizer is paused on this phone: its sound system does not handle it the way the equalizer needs, so your music plays without it instead of stopping. To help get it working here, run sfeq --diag in the Terminal and share the file it saves." })
        // not beside the note that asks for a restart: it works after that
        else if (limited === "phone")
            p.push({ "title": "Not used for Bluetooth", "error": false,
                     "text": limitedNow ? "The phone's sound system ended unexpectedly. To be safe the equalizer only changes the sound of the phone's speaker and wired headphones until you restart the phone: Bluetooth music and calls in Android apps play without it."
                           : "This version of the equalizer cannot handle every kind of music safely in this phone's sound system. So it only changes the sound of the phone's speaker and wired headphones: Bluetooth music and calls in Android apps play without it. An update of the equalizer can bring that back." })
        else if (limited && soundSteps === 0)
            p.push({ "title": "Paused on this phone", "error": false,
                     "text": limitedNow ? "The phone's sound system ended unexpectedly. To be safe your music plays without the equalizer until you restart the phone."
                           : "This version of the equalizer cannot work safely in this phone's sound system, so your music plays without it. An update of the equalizer can bring it back." })
        for (var i = 0; i < btSilent.length; i++)
            p.push({ "name": btSilent[i].name || "A Bluetooth device", "title": ": no sound", "error": true, "restart": true, "text": btSilentText(btSilent[i]) })
        if (wasSilent && btSilent.length === 0)
            p.push({ "name": wasSilent.name || "A Bluetooth device", "title": " had no sound", "error": false, "restart": true,
                     "text": "Connect it again. If it stays silent, disconnect it, tap Restart sound, and connect it after that." })
        if (soundAdvice && !p.some(function (x) { return x.restart === true }))
            p.push({ "title": "Sound restart advised", "error": false, "restart": true,
                     "text": "The phone's sound system has run for long. After many connections it can no longer reach Bluetooth devices: they connect, but stay silent. Restarting the sound when it suits you prevents that." })
        return p
    }

    // The one note on the first page after an install or an update: what is
    // still missing comes with a restart of the sound. Not beside a problem
    // that asks for the same.
    readonly property bool restartNote: loaded && (serviceUp || restartingSound) && soundSteps > 0 && (eqLoaded || needsRestart)
                                        && btSilent.length === 0 && !soundAdvice
    readonly property string restartNoteTitle: soundSteps > 1 ? "Two steps left: restart the sound twice" : "One step left: restart the sound"
    readonly property string restartNoteText: restartingSound ? "Restarting the sound..."
        : soundDevice ? "Disconnect " + soundDevice + ", restart the sound, connect it again."
                      : "Music stops for a few seconds, the phone stays on."
    // A connected Bluetooth device, "": none. Restarting the sound leaves it
    // without its music channel, so the service refuses then, also for one that
    // is silent: it has to connect again after the restart.
    readonly property string soundDevice: {
        var l = outputs.filter(function (o) { return o.kind === "bluetooth" && (o.connected || o.linked) })
        return l.length > 0 ? outputName(l[0].key) : btDev ? btDev.name || "the Bluetooth device"
             : btSilent.length > 0 ? btSilent[0].name || "the Bluetooth device" : ""
    }

    // parts of an update the running sound system could not take
    readonly property string oldPluginText: serviceUp && eqLoaded && oldPlugin
        ? "The equalizer keeps working with the version from before the update; the new one starts when the sound is restarted." : ""
    readonly property string callRulesText: !serviceUp ? ""
        : callRules === "missing" ? "The better sound for calls in Android apps (Discord, Teams, ...) starts when the sound is restarted. Everything else works now."
        : callRules === "old" ? "Calls in Android apps (Discord, Teams, ...) keep the sound setup from before the update until the sound is restarted."
        : callRules === "unknown" ? "Calls in Android apps (Discord, Teams, ...) may use an older sound setup until the sound is restarted." : ""

    DBusInterface {
        id: svc
        service: "org.sfeq"
        path: "/org/sfeq"
        iface: "org.sfeq"
        signalsEnabled: true
        function callChanged(on) { app.appCall = on; app.refreshStatus() }
        // also while the app is in the background, for its cover
        function outputChanged() { app.refreshStatus() }
    }

    function readSilent(s) {
        var now = s.btSilent || []
        if (now.length > 0) {
            wasSilent = now[0]
            wasSilentTimer.restart()
        } else if (wasSilent && (s.outputs || []).some(function (o) { return o.key === wasSilent.addr && (o.connected || o.linked) })) {
            wasSilent = null // it works
        }
        btSilent = now
    }
    Timer {
        id: wasSilentTimer
        interval: 300000
        onTriggered: app.wasSilent = null
    }

    function readSound(s) {
        preamp = s.preamp
        gains = s.gains
        preset = s.preset || "flat"
        custom = s.custom || null
        btProtect = !s.noBtProtect
        stereoWidth = s.width || 0
        bass = s.bass || 0
        loudness = s.loudness || 0
        enhancer = s.enhancer || "off"
    }

    // the output in use, with its sound when it is another one than before
    function readOutput(s) {
        var now = s.output || ""
        if (now !== output) {
            // what was changed just before still belongs to the old one
            if (sendTimer.running) {
                sendTimer.stop()
                sendNow()
            }
            readSound(s)
            output = now
        }
        outputs = s.outputs || []
    }

    function load() {
        svc.typedCall("State", [], function (json) {
            var s = JSON.parse(json)
            eqOn = s.enabled
            readSound(s)
            output = s.output || ""
            outputs = s.outputs || []
            eqLoaded = s.active
            unsupported = s.unsupported === true
            needsRestart = s.restart === true
            soundSteps = s.soundSteps || 0
            oldPlugin = s.oldPlugin === true
            callRules = s.callRules || ""
            compat = s.compat === true
            onSpeaker = s.speaker !== false
            onBluetooth = s.bluetooth === true
            hdVoice = s.hdVoice === true
            hdVoicePending = s.hdVoicePending === true
            hdVoiceRefused = s.hdVoiceRefused === true
            hdVoiceMissing = s.hdVoiceMissing === true
            appCall = s.appCall === true
            if (typeof s.callMusicLevel === "number")
                callMusicLevel = s.callMusicLevel
            appCallMic = s.appCallMic || ""
            btDev = s.btDevice || null
            limited = s.limited || ""
            limitedNow = !!s.limitedNow
            readSilent(s)
            soundAdvice = s.soundAdvice === true
            soundSince = s.soundSince || 0
            serviceSince = s.serviceSince || 0
            serviceUp = true
            settingsOk = true
            loaded = true
        }, function () { serviceUp = false; loaded = true })
    }

    // only the parts the service changes on its own (output, sink loaded)
    function refreshStatus() {
        svc.typedCall("State", [], function (json) {
            var s = JSON.parse(json)
            eqLoaded = s.active
            unsupported = s.unsupported === true
            needsRestart = s.restart === true
            soundSteps = s.soundSteps || 0
            oldPlugin = s.oldPlugin === true
            callRules = s.callRules || ""
            compat = s.compat === true
            onSpeaker = s.speaker !== false
            onBluetooth = s.bluetooth === true
            hdVoicePending = s.hdVoicePending === true
            hdVoiceRefused = s.hdVoiceRefused === true
            hdVoiceMissing = s.hdVoiceMissing === true
            appCall = s.appCall === true
            btDev = s.btDevice || null
            limited = s.limited || ""
            limitedNow = !!s.limitedNow
            readSilent(s)
            soundAdvice = s.soundAdvice === true
            soundSince = s.soundSince || 0
            serviceSince = s.serviceSince || 0
            if (!callMusicDragging && !callMusicTimer.running && typeof s.callMusicLevel === "number")
                callMusicLevel = s.callMusicLevel
            serviceUp = true
            // the service came up after the app: read its settings now
            if (settingsOk)
                readOutput(s)
            else
                load()
            checkRestarted()
        }, function () { serviceUp = false })
    }
    Timer {
        id: poll
        interval: 4000
        repeat: true
        triggeredOnStart: true // what is shown is old when the app is opened again
        running: Qt.application.active && app.loaded
        onTriggered: app.refreshStatus()
    }

    function send() {
        // never overwrite the service's settings with the app's defaults
        if (!loaded || !settingsOk)
            return
        sendTimer.restart()
    }

    Timer {
        id: sendTimer
        interval: 80
        onTriggered: app.sendNow()
    }
    function sendNow() {
        var s = { "enabled": app.eqOn, "preamp": app.preamp, "gains": app.gains, "preset": app.preset,
                  "width": app.stereoWidth, "bass": app.bass, "loudness": app.loudness, "enhancer": app.enhancer,
                  "noBtProtect": !app.btProtect, "hdVoice": app.hdVoice,
                  "appCallMic": app.appCallMic }
        if (app.output)
            s.output = app.output
        if (app.custom)
            s.custom = app.custom
        // not taken: show what really is, not what was asked for
        svc.typedCall("Set", [{ "type": "s", "value": JSON.stringify(s) }], function () { }, function () { app.settingsOk = false; app.load() })
    }

    // ---- the outputs

    // one of them; the one in use with what is set right now
    function outputOf(key) {
        var bt = silentOf(key) || (btDev && btDev.addr === key ? btDev : null)
        var o = outputs.filter(function (x) { return x.key === key })[0]
                || (bt ? { "key": key, "kind": "bluetooth", "name": bt.name, "connected": key === output } : null)
                || (/^([0-9A-F]{2}:){5}[0-9A-F]{2}$/.test(key) ? { "key": key, "kind": "bluetooth", "connected": key === output } : null)
                || { "key": key, "kind": onSpeaker ? "speaker" : onBluetooth ? "bluetooth" : "wired", "connected": key === output }
        if (key !== output)
            return o
        return { "key": key, "kind": o.kind, "name": o.name, "connected": true, "battery": o.battery,
                 "preamp": preamp, "gains": gains, "preset": preset, "custom": custom, "noBtProtect": !btProtect,
                 "width": stereoWidth, "bass": bass, "loudness": loudness, "enhancer": enhancer }
    }

    function outputName(key) {
        var o = outputOf(key)
        return o.kind === "speaker" ? "Phone speaker" : o.kind === "wired" ? "Wired headphones"
             : o.name || (btDev && (btDev.addr === key || key === "") ? btDev.name : "") || "Bluetooth device"
    }

    // "80%", or all of them: "left 80%, right 90%, case 50%"; "": not known
    function batteryList(list) {
        return list.map(function (b) { return (b.part ? b.part + " " : "") + b.level + "%" }).join(", ")
    }
    function batteries(key) { return serviceUp && outputOf(key).battery || [] }
    function batteryText(key) { return batteryList(batteries(key)) }

    // the entry of a device no sound can go to, null: there is none
    function silentOf(key) {
        var l = btSilent.filter(function (d) { return d.addr === key })
        return l.length > 0 ? l[0] : null
    }

    // "Rock, enhancer Music, battery 80%"
    function soundText(key) {
        if (silentOf(key))
            return "Connected, but no sound can go to it"
        var o = outputOf(key)
        var t = presetNames[Math.max(0, presetIds.indexOf(o.preset))] + ", enhancer " + enhancerNames[Math.max(0, enhancerIds.indexOf(o.enhancer))]
        // first what matters most: a long line is cut at the end
        if (o.kind === "bluetooth" && o.noBtProtect)
            t = "Protection off, " + t
        var b = batteryText(key)
        if (b)
            t += ", battery " + b
        return t
    }

    function pickPreset(key, id) {
        if (key === output) {
            applyPreset(id)
            return
        }
        var o = outputOf(key)
        setSound(key, { "preset": id, "gains": (id === "custom" ? o.custom || o.gains : presets[id]).slice() })
    }

    function pickEnhancer(key, id) {
        if (key === output) {
            applyEnhancer(id)
            return
        }
        var p = enhancerPresets[id]
        setSound(key, p ? { "enhancer": id, "width": p[0], "bass": p[1], "loudness": p[2] } : { "enhancer": id })
    }

    function setProtect(key, on) {
        if (key === output) {
            btProtect = on
            send()
        } else {
            setSound(key, { "noBtProtect": !on })
        }
    }

    // changes a part of the sound of an output that is not in use
    function setSound(key, change) {
        outputs = outputs.map(function (o) {
            if (o.key !== key)
                return o
            var n = {}
            for (var i in o) n[i] = o[i]
            for (var j in change) n[j] = change[j]
            return n
        })
        svc.typedCall("SetSound", [{ "type": "s", "value": key }, { "type": "s", "value": JSON.stringify(change) }],
                      function () { app.refreshStatus() }, function () { app.refreshStatus() })
    }

    function forgetSound(key) {
        svc.typedCall("ForgetSound", [{ "type": "s", "value": key }],
                      function () { app.refreshStatus() }, function () { app.refreshStatus() })
    }

    readonly property var btLevelIds: ["sbc", "sbc_xq_453", "sbc_xq_552"]
    readonly property var btLevelNames: ["Standard", "High", "Highest"]

    function btLevelName(id) {
        var i = btLevelIds.indexOf(id)
        return i < 0 ? id : btLevelNames[i]
    }

    // a level of the connected device, null: it cannot use that one
    function btLevel(id) {
        var l = btDev && btDev.levels ? btDev.levels.filter(function (x) { return x.id === id }) : []
        return l.length > 0 ? l[0] : null
    }

    function btLevelText(id) {
        var l = btLevel(id), t = btLevelName(id)
        if (!l)
            return t
        if (l.kbps > 0)
            t += ", " + l.kbps + " kbit/s"
        return t + (l.state === "testing" ? " (being tested)"
                  : l.state === "failed" ? " (did not work)"
                  : l.state === "noise" ? " (plays as noise)"
                  : l.state === "maybe" ? " (may not work)" : "")
    }

    // it plays another level than the chosen one, and no other reason says enough
    function otherChoice() {
        return (btDev.reason === "reconnected" || btDev.reason === "unknown")
               && !!btDev.choice && btDev.choice !== btDev.codecNow
    }
    // what the connected device plays and, if that differs, what was chosen: for
    // the first page and the device's own
    function btNowText() {
        var now = btLevelName(btDev.codecNow), l = btLevel(btDev.codecNow)
        if (btDev.later)
            return now + " now, " + btLevelName(btDev.later) + (btDev.auto ? " in a longer pause" : " at the next pause")
        if (otherChoice())
            return now + " now, " + btLevelName(btDev.choice) + " chosen"
        return now + (l && l.state === "testing" ? ", being tested" : btDev.kbps > 0 ? ", " + btDev.kbps + " kbit/s" : "")
    }

    // the same with the reason, and what helps
    function btDevText() {
        if (!btDev)
            return ""
        var now = btLevelName(btDev.codecNow), l = btLevel(btDev.codecNow)
        var t = (btDev.later || otherChoice() ? "" : "Playing now: ") + btNowText() + "."
        if (btDev.auto)
            return t + " It comes by itself, once, when the music pauses for about half a minute."
        if (btDev.later)
            return t + " Pause the music for about ten seconds."
        if (l && l.state === "testing")
            t += " " + now + " is being tested: play music for a few minutes, then pause it for half a minute."
        if (btDev.reason === "reconnected")
            t += " The device connected at " + now + ". Choose " + btLevelName(btDev.choice) + " again to use it, or tap " + now + " to keep it."
        else if (btDev.reason === "unsupported")
            t += " This device cannot play a higher level."
        else if (btDev.reason === "unknown")
            t += " The device did not say which higher levels it can play."
        var bad = (btDev.levels || []).filter(function (x) { return x.state === "failed" })
        if (bad.length > 0)
            t += " " + bad.map(function (x) { return btLevelName(x.id) }).join(" and ") + " did not work on this device."
        return t
    }

    // a device that is connected, but no sound can go to it
    function btSilentText(d) {
        var here = onBluetooth ? outputName(output) : onSpeaker ? "the phone's speaker" : "the wired headphones"
        return (d.name || "A Bluetooth device") + " is connected, but its music channel does not work: no sound can go to it. "
               + (d.addr && d.addr === output ? "" : "Music plays on " + here + " instead. ")
               + (soundAdvice ? "The phone's sound system has run for long and may not reach Bluetooth devices any more: disconnect the device, tap Restart sound, then connect it again."
                              : "Disconnect it and connect it again: put headphones in their case and take them out, or switch a speaker off and on. If that does not help, disconnect it, tap Restart sound, then connect it again. As the last resort, remove the device in the Bluetooth settings and pair it again.")
    }

    // only ever called by a tap on "Restart sound"
    function restartSound() {
        if (restartingSound || restartAsked)
            return
        restartRefused = ""
        restartAsked = true
        restartSilent = btSilent.length > 0
        var from = [soundSince, serviceSince]
        svc.typedCall("RestartSound", [{ "type": "s", "value": "app" }], function (no) {
            restartAsked = false
            restartRefused = no
            if (no) {
                refusedTimer.restart()
                return
            }
            wasSilent = null
            restartFrom = from
            restartingSound = true
            restartLimit.restart()
        }, function () { restartAsked = false; restartRefused = "The sound could not be restarted."; refusedTimer.restart() })
    }
    // the equalizer's service is restarted too: until both run anew, and the
    // equalizer is loaded, its answers are not the real state yet. That a
    // device is still silent it says only after about ten seconds.
    function checkRestarted() {
        if (!restartingSound || soundSince <= 0 || soundSince === restartFrom[0] || serviceSince === restartFrom[1]
                || !eqLoaded && !(needsRestart && soundSteps === 0)) // it did not help: say so
            return
        if (!restartSilent || onBluetooth || btSilent.length > 0 || Date.now() - serviceSince >= 15000)
            restartingSound = false
    }
    Timer {
        interval: 1000
        repeat: true
        running: app.restartingSound
        onTriggered: app.refreshStatus()
    }
    Timer {
        id: refusedTimer
        interval: 20000
        onTriggered: app.restartRefused = "" // the call may be over
    }
    Timer {
        id: restartLimit
        interval: 60000
        onTriggered: app.restartingSound = false // whatever it is now
    }

    // the service answers, and not from before a restart of the sound
    readonly property bool stateKnown: serviceUp && !restartingSound

    // why the quality of a device cannot be shown
    function noQualityText(key) {
        return limitedNow ? "Its Bluetooth quality cannot be chosen until you restart the phone, because the phone's sound system ended unexpectedly."
             : limited ? "Its Bluetooth quality cannot be chosen: this version of the equalizer cannot do it safely in this phone's sound system."
             : restartingSound ? "Its Bluetooth quality is not known while the sound restarts."
             : !serviceUp ? "Its Bluetooth quality is not known: the equalizer service is not running."
             : silentOf(key) ? "Its Bluetooth quality can be chosen when its music channel works again."
             : outputOf(key).linked ? "Its Bluetooth quality can be chosen when music goes to it."
             : !outputOf(key).connected ? "Connect it to choose its Bluetooth quality."
             : btDev ? "Its Bluetooth quality can be chosen when music goes to it. Now it goes to " + (btDev.name || "another Bluetooth device") + "."
                     : "Its Bluetooth quality is not known yet. That takes a few seconds after connecting, and does not work during a call."
    }

    // the same in short, for the row on the first page
    function noQualityShort(key) {
        return silentOf(key) ? "When its music channel works again"
             : outputOf(key).linked ? "When music goes to it" : "Not known yet"
    }

    function showBtDevLevel(id) {
        var d = JSON.parse(JSON.stringify(btDev))
        d.level = id
        d.later = id === d.codecNow ? "" : id
        d.auto = false
        d.choice = id
        if (d.reason === "reconnected")
            d.reason = ""
        btDev = d
    }

    // a level the user tapped: another one, or the one that plays although
    // another was chosen, which is the choice then. The only way to a level:
    // it asks first, unless the level has proven itself on this device
    function pickBtLevel(id) {
        if (!btDev)
            return
        var was = btDev, old = was.level
        // one that comes by itself may be asked for sooner
        if (id === old && !btDev.auto && !(btDev.choice && btDev.choice !== id && id === btDev.codecNow))
            return
        var addr = btDev.addr, l = btLevel(id), state = l && l.state || ""
        showBtDevLevel(id)
        if (id === "sbc" || state === "proven") {
            sendBtDevCodec(addr, id)
            return
        }
        var dialog = pageStack.push(btWarning, { "warn": state, "level": btLevelName(id), "slowRadio": btDev.slowRadio === true,
                                                 "deviceName": btDev.name || "this device" })
        dialog.accepted.connect(function () { app.sendBtDevCodec(addr, id) })
        dialog.rejected.connect(function () { if (app.btDev && app.btDev.addr === addr) app.btDev = was; app.refreshStatus() })
    }

    function sendBtDevCodec(addr, id) {
        svc.typedCall("SetBtDeviceCodec", [{ "type": "s", "value": addr }, { "type": "s", "value": id }],
                      function () { app.refreshStatus() }, function () { app.refreshStatus() })
    }

    // before a level that has not proven itself on the device
    Component {
        id: btWarning
        Dialog {
            property string warn
            property string level
            property bool slowRadio
            property string deviceName
            Column {
                width: parent.width
                spacing: Theme.paddingLarge
                DialogHeader { acceptText: "Try it"; cancelText: "Cancel" }
                Label {
                    x: Theme.horizontalPageMargin
                    width: parent.width - 2 * x
                    wrapMode: Text.Wrap
                    color: Theme.highlightColor
                    textFormat: Text.PlainText
                    text: warn === "noise" ? deviceName + " is known to play the higher levels as noise. Turn the volume down before you try."
                        : (warn === "failed" ? level + " did not work on " + deviceName + " before."
                                             : level + " may not work on " + deviceName + (slowRadio ? ": its radio is slower than this level is made for." : "."))
                          + " The headphones may freeze: they go silent and do not connect until you put them in their case and take them out again (or switch the speaker off and on). After that they normally play at Standard again."
                }
            }
        }
    }

    function applyPreset(id) {
        preset = id
        if (id === "custom")
            gains = custom ? custom.slice() : gains.slice()
        else
            gains = presets[id].slice()
        send()
    }

    function applyEnhancer(id) {
        enhancer = id
        if (id !== "custom") {
            var p = enhancerPresets[id]
            stereoWidth = p[0]; bass = p[1]; loudness = p[2]
        }
        send()
    }

    function setEnhance(which, v) {
        if (which === 0) stereoWidth = v
        else if (which === 1) bass = v
        else loudness = v
        enhancer = "custom"
        send()
    }

    function setGain(i, v) {
        var g = gains.slice()
        g[i] = v
        gains = g
        preset = "custom"
        custom = g.slice()
        send()
    }

    function toggle() { eqOn = !eqOn; send() }
    function setPreamp(v) { preamp = v; send() }
    function lowerPreamp() { setPreamp(Math.max(-12, -Math.ceil(maxBoost))) }
    function resetAll() { preamp = 0; applyEnhancer("off"); applyPreset("flat") }
    function setHdVoice(on) { hdVoice = on; send(); pendingCheck.restart() }
    Timer { id: pendingCheck; interval: 600; onTriggered: app.refreshStatus() }
    function setAppCallMic(id) {
        if (settingsOk && id !== appCallMic) { appCallMic = id; send() }
    }

    // sent at most every 120 ms while the slider is dragged
    function setCallMusic(v) {
        callMusicLevel = v
        if (!callMusicTimer.running)
            callMusicTimer.start()
    }
    Timer {
        id: callMusicTimer
        interval: 120
        onTriggered: svc.typedCall("SetCallMusic", [{ "type": "i", "value": app.callMusicLevel }])
    }

    function openPage(page, more) {
        var p = more || {}
        p.eq = app
        pageStack.push(Qt.resolvedUrl(page), p)
    }

    Component.onCompleted: load()

    initialPage: Component { FirstPage { eq: app } }

    cover: Component {
        CoverBackground {
            Label {
                id: coverTitle
                anchors { top: parent.top; topMargin: Theme.paddingLarge; horizontalCenter: parent.horizontalCenter }
                text: "Equalizer"
                font.pixelSize: Theme.fontSizeSmall
                color: Theme.secondaryColor
            }
            Label {
                id: coverState
                anchors { top: coverTitle.bottom; horizontalCenter: parent.horizontalCenter }
                width: parent.width - 2 * Theme.paddingLarge
                horizontalAlignment: Text.AlignHCenter
                truncationMode: TruncationMode.Fade
                text: app.eqOn ? app.presetName : "Off"
                font.pixelSize: Theme.fontSizeLarge
                color: app.eqOn ? Theme.highlightColor : Theme.secondaryColor
            }
            ResponseCurve {
                anchors { top: coverState.bottom; topMargin: Theme.paddingMedium; horizontalCenter: parent.horizontalCenter }
                width: parent.width - 2 * Theme.paddingLarge
                height: width * 0.55
                compact: true
                interactive: false
                gains: app.gains
                preamp: 0
                active: app.eqOn
                opacity: app.eqOn ? 1 : 0.4
            }
            CoverActionList {
                CoverAction {
                    iconSource: "image://theme/icon-cover-" + (app.eqOn ? "pause" : "play")
                    onTriggered: app.toggle()
                }
            }
        }
    }
}
