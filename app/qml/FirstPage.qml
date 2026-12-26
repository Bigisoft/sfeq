import QtQuick 2.6
import Sailfish.Silica 1.0

// The things used every day, without scrolling; everything else is on a
// page of its own behind a row that shows what is set. What comes and goes
// (problems, hints) has its room all the time, so nothing here ever moves.
Page {
    id: page

    property var eq

    readonly property var problem: eq.problems.length > 0 ? eq.problems[0] : null

    allowedOrientations: Orientation.Portrait

    // connected, but nothing plays on it: that comes before the phone's output
    readonly property bool silent: eq.btSilent.length > 0 && !eq.btDev && !eq.onBluetooth

    // the connected Bluetooth device the quality row is about, "": none
    readonly property string qualityKey: {
        if (eq.onBluetooth && eq.output)
            return eq.output // the one the row above names
        if (eq.btDev)
            return eq.btDev.addr
        if (eq.btSilent.length > 0)
            return eq.btSilent[0].addr || ""
        var linked = eq.outputs.filter(function (o) { return o.linked === true })
        return linked.length > 0 ? linked[0].key : ""
    }
    // what really plays, or why that is not known; never an old value
    function qualityValue() {
        var d = eq.btDev
        if (!eq.stateKnown)
            return "Not known"
        if (!d || d.addr !== qualityKey)
            return qualityKey ? eq.noQualityShort(qualityKey) : ""
        if (d.level !== d.codecNow)
            return "Switching to " + eq.btLevelName(d.level)
        if (d.later)
            return eq.btLevelName(d.codecNow) + " now, " + eq.btLevelName(d.later) + " at the next pause"
        var l = eq.btLevel(d.codecNow)
        return eq.btLevelName(d.codecNow) + (l && l.state === "testing" ? ", being tested" : d.kbps > 0 ? ", " + d.kbps + " kbit/s" : "")
    }
    function openQuality() { eq.openPage("DevicePage.qml", { "key": qualityKey, "showQuality": true }) }

    // "Devices" row: the one that plays, its state, and how many more
    function deviceName() {
        return silent ? eq.btSilent[0].name || "A Bluetooth device" : eq.outputName(eq.output)
    }
    function deviceValue() {
        if (silent)
            return ", no sound"
        var parts = [], more = eq.otherKeys.length
        if (eq.onBluetooth && !eq.btProtect)
            parts.push("protection off")
        // of several only what matters while listening: not the case, and just
        // the emptiest one when a warning needs the room; its page has all
        var known = eq.batteries(eq.output)
        var worn = known.filter(function (b) { return b.part !== "case" })
        if (worn.length > 1 && parts.length > 0)
            worn = [{ "level": Math.min.apply(null, worn.map(function (b) { return b.level })) }]
        if (known.length > 0)
            parts.push("battery " + eq.batteryList(worn.length > 0 ? worn : known))
        if (parts.length < 2 && more > 0)
            parts.push("and " + more + " more")
        return parts.length > 0 ? ", " + parts.join(", ") : ""
    }

    SilicaFlickable {
        anchors.fill: parent
        contentHeight: column.height + Theme.paddingMedium

        PullDownMenu {
            MenuItem { text: "About and updates"; onClicked: eq.openPage("AboutPage.qml") }
            MenuItem { text: "Reset this sound"; onClicked: eq.resetAll() }
            MenuItem { text: eq.eqOn ? "Turn off" : "Turn on"; onClicked: eq.toggle() }
        }

        Column {
            id: column
            width: parent.width

            // ---- header: state, output or problem, switch
            Item {
                width: parent.width
                height: Math.max(stateLabel.height, Theme.itemSizeLarge) + Theme.paddingLarge * 2

                Label {
                    id: stateLabel
                    x: Theme.horizontalPageMargin
                    anchors.verticalCenter: parent.verticalCenter
                    text: eq.eqOn ? "On" : "Off"
                    font.pixelSize: Theme.fontSizeHuge * 1.4
                    font.family: Theme.fontFamilyHeading
                    color: eq.eqOn ? Theme.highlightColor : Theme.secondaryColor
                    Behavior on color { ColorAnimation { duration: 200 } }
                }
                BackgroundItem {
                    id: statusItem
                    objectName: "status"
                    anchors { left: stateLabel.right; leftMargin: Theme.paddingLarge
                              right: powerSwitch.left; rightMargin: Theme.paddingSmall
                              verticalCenter: parent.verticalCenter }
                    height: Theme.itemSizeLarge
                    highlightedColor: "transparent"
                    // a title that says it all has a page only when it is cut
                    enabled: page.problem !== null && (page.problem.text !== "" || statusLabel.implicitWidth > statusLine.width - statusName.x)
                    onClicked: eq.openPage("ProblemPage.qml")

                    Column {
                        width: parent.width
                        anchors.verticalCenter: parent.verticalCenter
                        Label {
                            width: parent.width
                            truncationMode: TruncationMode.Fade
                            text: "Equalizer"
                            color: Theme.highlightColor
                            font.pixelSize: Theme.fontSizeLarge
                        }
                        Item {
                            id: statusLine
                            width: parent.width
                            height: statusLabel.height
                            readonly property color textColor: statusItem.highlighted ? Theme.highlightColor
                                : page.problem ? (page.problem.error ? Theme.errorColor : Theme.highlightColor)
                                               : Theme.secondaryHighlightColor
                            visible: page.problem !== null || (eq.serviceUp && eq.eqLoaded)
                            Image {
                                id: statusIcon
                                anchors.verticalCenter: parent.verticalCenter
                                width: Theme.iconSizeSmall; height: width
                                sourceSize.width: width; sourceSize.height: height
                                source: "image://theme/icon-m-" + (page.problem ? "warning" : eq.onSpeaker ? "speaker" : eq.onBluetooth ? "bluetooth" : "headphone")
                                        + "?" + parent.textColor
                            }
                            Label {
                                id: statusName
                                readonly property real room: parent.width - x - (statusArrow.visible ? statusArrow.width : 0)
                                anchors { left: statusIcon.right; leftMargin: Theme.paddingSmall }
                                width: Math.min(implicitWidth, Math.max(0, room - statusLabel.implicitWidth))
                                truncationMode: TruncationMode.Fade
                                text: page.problem && page.problem.name ? page.problem.name : ""
                                font.pixelSize: Theme.fontSizeExtraSmall
                                color: parent.textColor
                            }
                            Label {
                                id: statusLabel
                                objectName: "statusText"
                                anchors.left: statusName.right
                                width: Math.min(implicitWidth, statusName.room)
                                truncationMode: TruncationMode.Fade
                                text: page.problem ? page.problem.title
                                    : "Playing on " + eq.outputName(eq.output)
                                font.pixelSize: Theme.fontSizeExtraSmall
                                color: parent.textColor
                            }
                            Image {
                                id: statusArrow
                                anchors { left: statusLabel.right; verticalCenter: parent.verticalCenter }
                                visible: statusItem.enabled
                                width: Theme.iconSizeSmall; height: width
                                sourceSize.width: width; sourceSize.height: height
                                source: "image://theme/icon-m-right?" + parent.textColor
                            }
                        }
                    }
                }
                Switch {
                    id: powerSwitch
                    anchors { right: parent.right; rightMargin: Theme.horizontalPageMargin - Theme.paddingLarge
                              verticalCenter: parent.verticalCenter }
                    checked: eq.eqOn
                    automaticCheck: false
                    onClicked: eq.toggle()
                }
            }

            // ---- the curve
            ResponseCurve {
                x: Theme.horizontalPageMargin
                width: parent.width - 2 * x
                height: Math.round(width * 0.62)
                gains: eq.gains
                owner: eq.output
                preamp: eq.preamp
                active: eq.eqOn
                interactive: eq.eqOn
                opacity: eq.eqOn ? 1 : 0.5
                Behavior on opacity { FadeAnimator {} }
                onBandChanged: eq.setGain(band, gain)
            }
            Item { width: 1; height: Theme.paddingSmall }
            SteadyText {
                x: Theme.horizontalPageMargin
                width: parent.width - 2 * x
                horizontalAlignment: Text.AlignHCenter
                color: Theme.secondaryColor
                texts: ["Drag the curve to shape the sound", "Turn the equalizer on to change the sound"]
                text: texts[eq.eqOn ? 0 : 1]
            }

            Item { width: 1; height: Theme.paddingMedium }

            ChipRow {
                ids: eq.presetIds
                names: eq.presetNames
                current: eq.preset
                active: eq.eqOn
                onPicked: eq.applyPreset(id)
            }

            // ---- headroom hint
            BackgroundItem {
                objectName: "headroom"
                width: parent.width
                height: headroomText.height + 2 * Theme.paddingSmall
                enabled: eq.needsHeadroom
                opacity: eq.needsHeadroom ? 1 : 0
                Behavior on opacity { FadeAnimator {} }
                onClicked: eq.lowerPreamp()
                Image {
                    id: headroomIcon
                    x: Theme.horizontalPageMargin
                    anchors.verticalCenter: parent.verticalCenter
                    width: Theme.iconSizeSmall; height: width
                    sourceSize.width: width; sourceSize.height: height
                    source: "image://theme/icon-m-warning?" + Theme.highlightColor
                }
                SteadyText {
                    id: headroomText
                    function hint(db) { return "Strong boosts can distort loud songs. Tap to lower the preamp to " + db + " dB." }
                    anchors { left: headroomIcon.right; leftMargin: Theme.paddingMedium
                              right: parent.right; rightMargin: Theme.horizontalPageMargin
                              verticalCenter: parent.verticalCenter }
                    color: Theme.highlightColor
                    texts: [hint(-12)]
                    text: hint(-Math.ceil(eq.maxBoost))
                }
            }

            // ---- enhancer
            BackgroundItem {
                id: enhancerHeader
                objectName: "adjust"
                width: parent.width
                height: Theme.itemSizeExtraSmall
                onClicked: eq.openPage("EnhancerPage.qml")
                Label {
                    x: Theme.horizontalPageMargin
                    anchors.verticalCenter: parent.verticalCenter
                    font.pixelSize: Theme.fontSizeSmall
                    color: Theme.highlightColor
                    text: "Sound enhancer"
                }
                Label {
                    anchors { right: adjustArrow.left; verticalCenter: parent.verticalCenter }
                    font.pixelSize: Theme.fontSizeSmall
                    color: enhancerHeader.highlighted ? Theme.highlightColor : Theme.primaryColor
                    text: "Adjust"
                }
                Image {
                    id: adjustArrow
                    anchors { right: parent.right; rightMargin: Theme.horizontalPageMargin; verticalCenter: parent.verticalCenter }
                    width: Theme.iconSizeSmall; height: width
                    sourceSize.width: width; sourceSize.height: height
                    source: "image://theme/icon-m-right?" + (enhancerHeader.highlighted ? Theme.highlightColor : Theme.secondaryColor)
                }
            }
            ChipRow {
                ids: eq.enhancerIds
                names: eq.enhancerNames
                current: eq.enhancer
                active: eq.eqOn
                onPicked: eq.applyEnhancer(id)
            }
            SteadyText {
                x: Theme.horizontalPageMargin
                width: parent.width - 2 * x
                color: Theme.secondaryHighlightColor
                texts: eq.enhancerIds.map(function (id) { return eq.enhancerHints[id] })
                text: eq.enhancerHints[eq.enhancer] || ""
            }

            Item { width: 1; height: Theme.paddingLarge }

            // ---- the other pages
            ValueRow {
                objectName: "devicesRow"
                title: "Devices"
                name: page.deviceName()
                value: page.deviceValue()
                onClicked: eq.openPage("DevicesPage.qml")
            }
            // the only row that comes and goes: with a Bluetooth device
            ValueRow {
                objectName: "qualityRow"
                visible: page.qualityKey !== ""
                title: "Bluetooth quality"
                value: page.qualityValue()
                onClicked: page.openQuality()
            }
            ValueRow {
                objectName: "callsRow"
                title: "Calls"
                value: eq.appCall ? "Music during call " + (eq.callMusicLevel >= 0 ? eq.callMusicLevel : 100) + "%"
                                  : "HD voice " + (eq.hdVoice ? "on" : "off")
                onClicked: eq.openPage("CallsPage.qml")
            }
            ValueRow {
                objectName: "fineRow"
                title: "Fine tuning"
                value: "Preamp " + (eq.preamp >= 0 ? "+" : "") + eq.preamp.toFixed(1) + " dB"
                onClicked: eq.openPage("FineTuningPage.qml")
            }

            // One note at a time, and last, so that it moves nothing when it
            // comes or goes. What is installed comes before what could be.
            Item {
                objectName: "restartNote"
                width: parent.width
                height: noteColumn.height + 2 * Theme.paddingSmall
                visible: eq.restartNote
                Rectangle { anchors.fill: parent; color: Theme.rgba(Theme.highlightBackgroundColor, 0.25) }
                Column {
                    id: noteColumn
                    x: Theme.horizontalPageMargin
                    y: Theme.paddingSmall
                    width: parent.width - 2 * x
                    Label {
                        width: parent.width
                        visible: !refusal.visible
                        truncationMode: TruncationMode.Fade
                        font.pixelSize: Theme.fontSizeSmall
                        color: Theme.highlightColor
                        text: eq.restartNoteTitle
                    }
                    Label {
                        width: parent.width
                        visible: !refusal.visible
                        wrapMode: Text.Wrap
                        maximumLineCount: 2
                        elide: Text.ElideRight
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: Theme.primaryColor
                        text: eq.restartNoteText
                    }
                    Label {
                        id: refusal
                        objectName: "noteRefused"
                        width: parent.width
                        visible: text !== ""
                        wrapMode: Text.Wrap
                        font.pixelSize: Theme.fontSizeExtraSmall
                        color: Theme.primaryColor
                        text: eq.restartRefused
                    }
                    // with a device connected the service refuses, and its row
                    // above takes the room
                    Item { width: 1; height: Theme.paddingSmall; visible: noteButton.visible }
                    Button {
                        id: noteButton
                        objectName: "noteButton"
                        visible: !eq.soundDevice
                        anchors.horizontalCenter: parent.horizontalCenter
                        text: "Restart sound"
                        enabled: !eq.restartingSound && !eq.restartAsked
                        onClicked: eq.restartSound()
                    }
                }
            }
            BackgroundItem {
                id: updateNotice
                objectName: "updateNotice"
                width: parent.width
                height: updateLabel.height + 2 * Theme.paddingSmall
                visible: eq.newVersion !== "" && !eq.restartNote
                onClicked: Qt.openUrlExternally("https://github.com/Bigisoft/sfeq/releases/latest")
                Rectangle { anchors.fill: parent; color: Theme.rgba(Theme.highlightBackgroundColor, 0.25) }
                Label {
                    id: updateLabel
                    x: Theme.horizontalPageMargin
                    width: parent.width - 2 * x
                    anchors.verticalCenter: parent.verticalCenter
                    wrapMode: Text.Wrap
                    font.pixelSize: Theme.fontSizeSmall
                    color: updateNotice.highlighted ? Theme.highlightColor : Theme.primaryColor
                    text: "Version " + eq.newVersion + " is available. Tap to download it."
                }
            }
        }
        VerticalScrollDecorator {}
    }
}
