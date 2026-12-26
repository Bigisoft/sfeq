import QtQuick 2.6
import Sailfish.Silica 1.0
import Nemo.Configuration 1.0
import Nemo.DBus 2.0

ApplicationWindow {
    id: app
    ConfigurationValue { id: updateChecks; key: "/apps/sfupdate/enabled"; defaultValue: true }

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
    // the settings were read from the service: only then may they be sent
    property bool settingsOk: false
    property bool appCall: false
    property int callMusicLevel: -1
    // the slider for it is being dragged: do not move it meanwhile
    property bool callMusicDragging: false
    // microphone in app calls: "" the phone's, "headset" the headphones'
    property string appCallMic: ""
    // the connected Bluetooth music device from the service, or null:
    // { addr, name, codecNow, kbps, level, choice, reason, slowRadio,
    //   levels: [{ id, kbps, state }] }, the levels it can be asked for
    property var btDev: null
    // connected devices without a music channel: { name, working }
    property var btSilent: []
    property real stereoWidth: 0
    property real bass: 0
    property real loudness: 0
    property string enhancer: "off"
    property bool showBands: false

    readonly property var enhancerIds: ["off", "music", "movie", "voice", "custom"]
    readonly property var enhancerNames: ["Off", "Music", "Movie", "Voice", "Custom"]
    readonly property var enhancerHints: ({
        "off": "Sound as recorded.",
        "music": "Wider stereo, fuller bass and a little extra loudness.",
        "movie": "Big and wide, with deep bass and clearer dialogue at low volume.",
        "voice": "Keeps speech clear and even, for podcasts and audiobooks.",
        "custom": "Your own mix of the three settings below."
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

    DBusInterface {
        id: svc
        service: "org.sfeq"
        path: "/org/sfeq"
        iface: "org.sfeq"
        signalsEnabled: true
        function callChanged(on) { app.appCall = on; app.refreshStatus() }
    }

    function load() {
        svc.typedCall("State", [], function (json) {
            var s = JSON.parse(json)
            eqOn = s.enabled
            preamp = s.preamp
            gains = s.gains
            preset = s.preset || "flat"
            custom = s.custom || null
            eqLoaded = s.active
            unsupported = s.unsupported === true
            needsRestart = s.restart === true
            oldPlugin = s.oldPlugin === true
            callRules = s.callRules || ""
            compat = s.compat === true
            onSpeaker = s.speaker !== false
            onBluetooth = s.bluetooth === true
            btProtect = !s.noBtProtect
            hdVoice = s.hdVoice === true
            hdVoicePending = s.hdVoicePending === true
            hdVoiceRefused = s.hdVoiceRefused === true
            appCall = s.appCall === true
            if (typeof s.callMusicLevel === "number")
                callMusicLevel = s.callMusicLevel
            appCallMic = s.appCallMic || ""
            btDev = s.btDevice || null
            btSilent = s.btSilent || []
            stereoWidth = s.width || 0
            bass = s.bass || 0
            loudness = s.loudness || 0
            enhancer = s.enhancer || "off"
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
            oldPlugin = s.oldPlugin === true
            callRules = s.callRules || ""
            compat = s.compat === true
            onSpeaker = s.speaker !== false
            onBluetooth = s.bluetooth === true
            hdVoicePending = s.hdVoicePending === true
            hdVoiceRefused = s.hdVoiceRefused === true
            appCall = s.appCall === true
            btDev = s.btDevice || null
            btSilent = s.btSilent || []
            if (!callMusicDragging && typeof s.callMusicLevel === "number")
                callMusicLevel = s.callMusicLevel
            serviceUp = true
            // the service came up after the app: read its settings now
            if (!settingsOk)
                load()
        }, function () { serviceUp = false })
    }
    Timer {
        interval: 4000
        repeat: true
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
        onTriggered: {
            var s = { "enabled": app.eqOn, "preamp": app.preamp, "gains": app.gains, "preset": app.preset,
                      "width": app.stereoWidth, "bass": app.bass, "loudness": app.loudness, "enhancer": app.enhancer,
                      "noBtProtect": !app.btProtect, "hdVoice": app.hdVoice,
                      "appCallMic": app.appCallMic }
            if (app.custom)
                s.custom = app.custom
            svc.typedCall("Set", [{ "type": "s", "value": JSON.stringify(s) }])
        }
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
                  : l.state === "refused" ? " (refused)"
                  : l.state === "noise" ? " (plays as noise)"
                  : l.state === "maybe" ? " (may not work)" : "")
    }

    // what the connected device really plays, and why that is not the choice
    function btDevText() {
        if (!btDev)
            return ""
        var now = btLevelName(btDev.codecNow), l = btLevel(btDev.codecNow)
        var t = "Playing now: " + now + (btDev.kbps > 0 ? ", " + btDev.kbps + " kbit/s" : "") + "."
        if (btDev.level !== btDev.codecNow)
            return t + " Switching to " + btLevelName(btDev.level) + "."
        if (l && l.state === "testing")
            t += " This level is being tested: play music for a few minutes, then pause it for half a minute."
        if (btDev.reason === "reconnected")
            t += " You chose " + btLevelName(btDev.choice) + ", but the device connected at " + now + ". Choose " + btLevelName(btDev.choice) + " again to use it, or tap " + now + " to keep it."
        else if (btDev.reason === "unsupported")
            t += " This device cannot play a higher level."
        else if (btDev.reason === "unknown")
            t += " The device did not say which higher levels it can play."
        var bad = (btDev.levels || []).filter(function (x) { return x.state === "failed" })
        if (bad.length > 0)
            t += " " + bad.map(function (x) { return btLevelName(x.id) }).join(" and ") + " did not work on this device."
        return t
    }

    // devices that are connected but have no music channel
    function btSilentText() {
        return btSilent.map(function (d) {
            var n = d.name || "A Bluetooth device"
            return n + " is connected, but its music channel is not: no sound can go to it. "
                   + (d.working ? "Trying to get it back, this can take a minute."
                                : "Put the headphones in their case, take them out and let them connect by themselves (or switch the speaker off and on). Only if that does not help, remove the device in the Bluetooth settings and pair it again.")
        }).join("\n")
    }

    function showBtDevLevel(id) {
        var d = JSON.parse(JSON.stringify(btDev))
        d.level = id
        btDev = d
    }

    function setBtDevCodec(id) {
        if (!btDev || id === btDev.level)
            return
        var addr = btDev.addr, old = btDev.level, l = btLevel(id)
        var warn = l && l.state ? l.state : ""
        showBtDevLevel(id)
        if (warn === "failed" || warn === "maybe" || warn === "noise") {
            var dialog = pageStack.push(btWarning, { "warn": warn, "level": btLevelName(id), "slowRadio": btDev.slowRadio === true,
                                                     "deviceName": btDev.name || "this device" })
            dialog.accepted.connect(function () { app.sendBtDevCodec(addr, id) })
            dialog.rejected.connect(function () { if (app.btDev && app.btDev.addr === addr) app.showBtDevLevel(old) })
            return
        }
        sendBtDevCodec(addr, id)
    }

    // the device came back at another level than the chosen one, and the
    // user taps the one that plays: that is the choice now
    function keepBtLevel(id) {
        if (btDev && btDev.choice && btDev.choice !== id && id === btDev.codecNow && id === btDev.level)
            sendBtDevCodec(btDev.addr, id)
    }

    function sendBtDevCodec(addr, id) {
        svc.typedCall("SetBtDeviceCodec", [{ "type": "s", "value": addr }, { "type": "s", "value": id }],
                      function () { app.refreshStatus() }, function () { app.refreshStatus() })
    }

    // before a level that did not work on the device, or may not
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
                    text: warn === "noise" ? deviceName + " is known to play the higher levels as noise. Turn the volume down before you try."
                        : (warn === "failed" ? level + " did not work on " + deviceName + " before."
                                             : level + " may not work on " + deviceName + (slowRadio ? ": its radio is slower than this level is made for." : "."))
                          + " The headphones may freeze: they go silent and do not connect until you put them in their case and take them out again (or switch the speaker off and on). If it does not work, the equalizer goes back to a level that does."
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

    Component.onCompleted: load()

    initialPage: Component {
        Page {
            allowedOrientations: Orientation.Portrait

            SilicaFlickable {
                id: flick
                anchors.fill: parent
                contentHeight: column.height + Theme.paddingLarge

                PullDownMenu {
                    MenuItem {
                        text: "Reset everything"
                        onClicked: { app.preamp = 0; app.applyEnhancer("off"); app.applyPreset("flat") }
                    }
                    MenuItem {
                        text: app.showBands ? "Hide band sliders" : "Show band sliders"
                        onClicked: app.showBands = !app.showBands
                    }
                }

                Column {
                    id: column
                    width: parent.width
                    BackgroundItem {
                        id: updateNotice
                        width: parent.width
                        height: updateLabel.height + 2 * Theme.paddingMedium
                        visible: updateAvail.value !== "" && updateChecks.value !== false
                        onClicked: Qt.openUrlExternally("https://github.com/Bigisoft/sfeq/releases/latest")
                        ConfigurationValue { id: updateAvail; key: "/apps/sfupdate/available/sfeq"; defaultValue: "" }
                        Rectangle { anchors.fill: parent; color: Theme.rgba(Theme.highlightBackgroundColor, 0.25) }
                        Label {
                            id: updateLabel
                            x: Theme.horizontalPageMargin
                            width: parent.width - 2 * x
                            anchors.verticalCenter: parent.verticalCenter
                            wrapMode: Text.Wrap
                            font.pixelSize: Theme.fontSizeSmall
                            color: updateNotice.highlighted ? Theme.highlightColor : Theme.primaryColor
                            text: "Version " + updateAvail.value + " is available. Tap to open the download page."
                        }
                    }

                    // ---- header: state, output, switch
                    Item {
                        width: parent.width
                        height: Math.max(stateLabel.height, Theme.itemSizeLarge) + Theme.paddingLarge * 2

                        Label {
                            id: stateLabel
                            x: Theme.horizontalPageMargin
                            anchors.verticalCenter: parent.verticalCenter
                            text: app.eqOn ? "On" : "Off"
                            font.pixelSize: Theme.fontSizeHuge * 1.4
                            font.family: Theme.fontFamilyHeading
                            color: app.eqOn ? Theme.highlightColor : Theme.secondaryColor
                            Behavior on color { ColorAnimation { duration: 200 } }
                        }
                        Column {
                            anchors { left: stateLabel.right; leftMargin: Theme.paddingLarge
                                      right: powerSwitch.left; rightMargin: Theme.paddingSmall
                                      verticalCenter: parent.verticalCenter }
                            Label {
                                width: parent.width
                                truncationMode: TruncationMode.Fade
                                text: "Equalizer"
                                color: Theme.highlightColor
                                font.pixelSize: Theme.fontSizeLarge
                            }
                            Row {
                                spacing: Theme.paddingSmall
                                visible: app.serviceUp && app.eqLoaded
                                Image {
                                    anchors.verticalCenter: parent.verticalCenter
                                    width: Theme.iconSizeSmall; height: width
                                    sourceSize.width: width; sourceSize.height: height
                                    source: (app.onSpeaker ? "image://theme/icon-m-speaker" : app.onBluetooth ? "image://theme/icon-m-bluetooth" : "image://theme/icon-m-headphone")
                                            + "?" + Theme.secondaryHighlightColor
                                }
                                Label {
                                    anchors.verticalCenter: parent.verticalCenter
                                    text: app.onSpeaker ? "Speaker, protection on" : app.onBluetooth ? (app.btProtect ? "Bluetooth, protection on" : "Bluetooth, protection off") : "Headphones"
                                    font.pixelSize: Theme.fontSizeExtraSmall
                                    color: Theme.secondaryHighlightColor
                                }
                            }
                        }
                        Switch {
                            id: powerSwitch
                            anchors { right: parent.right; rightMargin: Theme.horizontalPageMargin - Theme.paddingLarge
                                      verticalCenter: parent.verticalCenter }
                            checked: app.eqOn
                            automaticCheck: false
                            onClicked: app.toggle()
                        }
                    }

                    Label {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        color: Theme.errorColor
                        visible: app.loaded && (!app.serviceUp || !app.eqLoaded)
                        bottomPadding: Theme.paddingMedium
                        text: !app.serviceUp ? "The equalizer service is not running."
                              : app.unsupported ? "This phone is not supported: the equalizer could not find the phone's sound output, so your sound stays unchanged."
                              : app.needsRestart ? "This phone's sound system has to read the equalizer's settings first, and does that only when it starts. Restart the phone once; your settings are kept and apply from then on."
                                                 : "The equalizer is not loaded yet. If this stays, it starts with the next restart of the phone."
                    }

                    Label {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        color: Theme.highlightColor
                        visible: app.loaded && app.serviceUp && app.eqLoaded && app.compat
                        bottomPadding: Theme.paddingMedium
                        text: "The equalizer is paused on this phone: its sound system does not handle it the way the equalizer needs, so your music plays without it instead of stopping. To help get it working here, run sfeq --diag in the Terminal and share the file it saves."
                    }

                    // parts of an update the running sound system could not take
                    Label {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        font.pixelSize: Theme.fontSizeSmall
                        color: Theme.secondaryHighlightColor
                        visible: app.loaded && app.serviceUp && text.length > 0
                        bottomPadding: Theme.paddingMedium
                        text: (app.eqLoaded && app.oldPlugin ? "The equalizer keeps working with the version from before the update; the new one starts with the next restart of the phone. " : "")
                              + (app.callRules === "missing" ? "The better sound for calls in Android apps (Discord, Teams, ...) starts with the next restart of the phone. Everything else works now."
                                 : app.callRules === "old" ? "Calls in Android apps (Discord, Teams, ...) keep the sound setup from before the update until the next restart of the phone."
                                 : app.callRules === "unknown" ? "Calls in Android apps (Discord, Teams, ...) may use an older sound setup until the next restart of the phone." : "")
                    }

                    // ---- the curve
                    ResponseCurve {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        height: Math.round(width * 0.62)
                        gains: app.gains
                        preamp: app.preamp
                        active: app.eqOn
                        interactive: app.eqOn
                        opacity: app.eqOn ? 1 : 0.5
                        Behavior on opacity { FadeAnimator {} }
                        onBandChanged: app.setGain(band, gain)
                    }
                    Label {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        horizontalAlignment: Text.AlignHCenter
                        topPadding: Theme.paddingSmall
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: Theme.secondaryColor
                        text: app.eqOn ? "Drag the curve to shape the sound" : "Turn the equalizer on to change the sound"
                    }

                    Item { width: 1; height: Theme.paddingMedium }

                    ChipRow {
                        ids: app.presetIds
                        names: app.presetNames
                        current: app.preset
                        active: app.eqOn
                        onPicked: app.applyPreset(id)
                    }

                    // ---- headroom hint
                    BackgroundItem {
                        width: parent.width
                        height: app.needsHeadroom ? hintRow.height + 2 * Theme.paddingMedium : 0
                        visible: height > 0
                        clip: true
                        onClicked: { app.preamp = Math.max(-12, -Math.ceil(app.maxBoost)); app.send() }
                        Behavior on height { NumberAnimation { duration: 200 } }
                        Row {
                            id: hintRow
                            x: Theme.horizontalPageMargin
                            width: parent.width - 2 * x
                            anchors.verticalCenter: parent.verticalCenter
                            spacing: Theme.paddingMedium
                            Image {
                                anchors.verticalCenter: parent.verticalCenter
                                width: Theme.iconSizeSmall; height: width
                                sourceSize.width: width; sourceSize.height: height
                                source: "image://theme/icon-m-warning?" + Theme.highlightColor
                            }
                            Label {
                                width: parent.width - Theme.iconSizeSmall - parent.spacing
                                wrapMode: Text.Wrap
                                font.pixelSize: Theme.fontSizeExtraSmall
                                color: Theme.highlightColor
                                text: "Strong boosts can distort loud songs. Tap to lower the preamp to "
                                      + (-Math.ceil(app.maxBoost)) + " dB."
                            }
                        }
                    }

                    // ---- enhancer
                    SectionHeader { text: "Sound enhancer" }

                    ChipRow {
                        ids: app.enhancerIds
                        names: app.enhancerNames
                        current: app.enhancer
                        active: app.eqOn
                        onPicked: app.applyEnhancer(id)
                    }
                    Label {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        topPadding: Theme.paddingSmall
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: Theme.secondaryHighlightColor
                        text: app.enhancerHints[app.enhancer] || ""
                    }

                    Repeater {
                        model: [["Stereo width", "stereoWidth"], ["Bass enhancement", "bass"], ["Loudness", "loudness"]]
                        Slider {
                            id: enhSlider
                            width: column.width
                            enabled: app.eqOn
                            opacity: enabled ? 1 : 0.5
                            label: modelData[0]
                            minimumValue: 0
                            maximumValue: 100
                            stepSize: 5
                            // a plain value binding is lost after a drag; this one
                            // also follows presets and enhancer modes afterwards
                            Binding on value { value: app[modelData[1]]; when: !enhSlider.down }
                            valueText: Math.round(value) + "%"
                            onValueChanged: if (down) app.setEnhance(index, value)
                            onDownChanged: if (!down) app.setEnhance(index, value)
                        }
                    }

                    Label {
                        // the phone's speaker is always protected: no switch
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        topPadding: Theme.paddingMedium
                        bottomPadding: Theme.paddingMedium
                        color: Theme.highlightColor
                        text: "Speaker protection: always on"
                    }
                    Label {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: Theme.secondaryHighlightColor
                        text: "Keeps the phone's speaker from being damaged: deep bass it cannot play is filtered out and peaks are kept lower."
                    }
                    TextSwitch {
                        text: "Bluetooth protection"
                        description: "Keeps Bluetooth speakers and headphones from being overdriven: filters out the deepest rumble below about 35 Hz and keeps peaks lower. Wired headphones always get the full sound."
                        enabled: app.eqOn
                        opacity: enabled ? 1 : 0.5
                        automaticCheck: false
                        checked: app.btProtect
                        onClicked: { app.btProtect = !app.btProtect; app.send() }
                    }
                    Label {
                        // always shown; stands out while the protection is off
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: app.btProtect ? Theme.secondaryHighlightColor : Theme.errorColor
                        text: "Warning: with Bluetooth protection off, the full deep bass and peaks go to your Bluetooth device. Small Bluetooth speakers cannot play the deepest bass: at high volume with bass boosts it pushes them beyond their limits, and they can distort, rattle and be damaged for good."
                    }

                    Label {
                        visible: app.btDev === null
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: Theme.secondaryHighlightColor
                        text: "Bluetooth music quality: every device has its own. Connect one to see what it can play and to choose a level for it."
                    }

                    Label {
                        visible: app.btSilent.length > 0
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: Theme.errorColor
                        text: app.btSilentText()
                    }

                    // only while a Bluetooth device plays music
                    ComboBox {
                        id: btDevBox
                        visible: app.btDev !== null
                        width: parent.width
                        label: "Quality for " + (app.btDev && app.btDev.name ? app.btDev.name : "this device")
                        // what plays, or is being switched to; hidden items count too
                        Binding on currentIndex { value: app.btDev ? Math.max(0, app.btLevelIds.indexOf(app.btDev.level)) : 0 }
                        description: app.btDevText()
                        menu: ContextMenu {
                            MenuItem { text: app.btLevelText("sbc"); onClicked: app.keepBtLevel("sbc") }
                            MenuItem { text: app.btLevelText("sbc_xq_453"); onClicked: app.keepBtLevel("sbc_xq_453"); visible: app.btLevel("sbc_xq_453") !== null }
                            MenuItem { text: app.btLevelText("sbc_xq_552"); onClicked: app.keepBtLevel("sbc_xq_552"); visible: app.btLevel("sbc_xq_552") !== null }
                        }
                        onCurrentIndexChanged: app.setBtDevCodec(app.btLevelIds[currentIndex])
                    }

                    // ---- calls
                    SectionHeader { text: "Calls" }

                    TextSwitch {
                        text: "Bluetooth HD voice"
                        description: "Calls on Bluetooth headphones in wideband (16 kHz) instead of 8 kHz, when the headphones support it: clearer voices both ways."
                                     + (app.hdVoiceRefused ? " This phone's audio chip did not accept it: calls stay at 8 kHz."
                                        : app.hdVoicePending ? " Restart the phone to apply the change." : "")
                        automaticCheck: false
                        checked: app.hdVoice
                        onClicked: { app.hdVoice = !app.hdVoice; app.send(); pendingCheck.restart() }
                        Timer { id: pendingCheck; interval: 600; onTriggered: app.refreshStatus() }
                    }

                    ComboBox {
                        id: appMicBox
                        width: parent.width
                        label: "Microphone in app calls"
                        readonly property var ids: ["", "headset"]
                        Binding on currentIndex { value: Math.max(0, appMicBox.ids.indexOf(app.appCallMic)) }
                        description: "For calls in Android apps (Discord, Teams, ...) with Bluetooth headphones. Phone: the phone's microphone, the headphones keep the best sound. Headphones: the headphones' microphone, in call quality while the call lasts; music returns to full quality after the call."
                        menu: ContextMenu {
                            MenuItem { text: "Phone (best sound)" }
                            MenuItem { text: "Headphones (call quality)" }
                        }
                        onCurrentIndexChanged: {
                            var id = ids[currentIndex]
                            if (app.settingsOk && id !== app.appCallMic) { app.appCallMic = id; app.send() }
                        }
                    }

                    // only while an app call runs, like the top menu slider
                    Slider {
                        id: callMusicSlider
                        visible: app.appCall
                        width: parent.width
                        label: "Music during call, % of its normal volume (the volume keys set the voices)"
                        minimumValue: 0
                        maximumValue: 100
                        stepSize: 1
                        value: app.callMusicLevel >= 0 ? app.callMusicLevel : 100
                        valueText: Math.round(value) + "%"
                        onValueChanged: if (down && !callMusicTimer.running) callMusicTimer.start()
                        onDownChanged: { app.callMusicDragging = down; if (!down) callMusicTimer.restart() }
                        Timer {
                            id: callMusicTimer
                            interval: 120
                            onTriggered: {
                                app.callMusicLevel = Math.round(callMusicSlider.value)
                                svc.typedCall("SetCallMusic", [{ "type": "i", "value": app.callMusicLevel }])
                            }
                        }
                    }

                    // ---- fine tuning
                    SectionHeader { text: "Fine tuning" }

                    Slider {
                        id: preampSlider
                        width: parent.width
                        enabled: app.eqOn
                        opacity: enabled ? 1 : 0.5
                        label: "Preamp"
                        minimumValue: -12
                        maximumValue: 12
                        stepSize: 0.5
                        // a plain "value: app.preamp" stops following once the
                        // slider is dragged (the drag replaces the binding), so
                        // the headroom tip and Reset would not move it
                        Binding on value { value: app.preamp; when: !preampSlider.down }
                        valueText: (value > 0 ? "+" : "") + value.toFixed(1) + " dB"
                        onValueChanged: if (down) { app.preamp = value; app.send() }
                        onDownChanged: if (!down) { app.preamp = value; app.send() }
                    }

                    BackgroundItem {
                        width: parent.width
                        onClicked: app.showBands = !app.showBands
                        Label {
                            x: Theme.horizontalPageMargin
                            anchors.verticalCenter: parent.verticalCenter
                            text: "Band sliders"
                            color: parent.highlighted ? Theme.highlightColor : Theme.primaryColor
                        }
                        Image {
                            anchors { right: parent.right; rightMargin: Theme.horizontalPageMargin; verticalCenter: parent.verticalCenter }
                            source: "image://theme/icon-m-down"
                            rotation: app.showBands ? 180 : 0
                            Behavior on rotation { NumberAnimation { duration: 200 } }
                        }
                    }

                    Column {
                        width: parent.width
                        visible: app.showBands
                        Repeater {
                            model: 10
                            Slider {
                                id: bandSlider
                                width: column.width
                                enabled: app.eqOn
                                opacity: enabled ? 1 : 0.5
                                label: app.bandNames[index]
                                minimumValue: -12
                                maximumValue: 12
                                stepSize: 0.5
                                // follows presets and the curve, also after a drag
                                Binding on value { value: app.gains[index]; when: !bandSlider.down }
                                valueText: (value > 0 ? "+" : "") + value.toFixed(1) + " dB"
                                onValueChanged: if (down) app.setGain(index, value)
                                onDownChanged: if (!down) app.setGain(index, value)
                            }
                        }
                    }

                    Label {
                        x: Theme.horizontalPageMargin
                        width: parent.width - 2 * x
                        wrapMode: Text.Wrap
                        topPadding: Theme.paddingMedium
                        color: Theme.secondaryColor
                        font.pixelSize: Theme.fontSizeExtraSmall
                        text: "Works for Sailfish and Android apps on the speaker, on wired or USB headphones and on Bluetooth headphones. The equalizer never changes calls. On the speaker, deep bass it cannot play is always filtered out and peaks are kept lower to protect it; on Bluetooth the same is done for the deepest rumble unless you turn Bluetooth protection off."
                    }

                    TextSwitch {
                        text: "Check for updates"
                        description: "Once a day, asks GitHub whether a newer version of this app or of the other add-ons from the same author is out, and shows a notification. Applies to all of them."
                        checked: updateChecks.value !== false
                        onClicked: updateChecks.value = checked
                    }
                }
                VerticalScrollDecorator {}
            }
        }
    }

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
