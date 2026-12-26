import QtQuick 2.6
import Sailfish.Silica 1.0

// The sound of one output, also while it is not connected, and what else
// belongs to a Bluetooth device: its quality and its protection.
Page {
    id: page

    property var eq
    property string key
    // opened for its quality: that is in view from the start
    property bool showQuality: false

    readonly property var out: eq.outputOf(key)
    // stays when the device goes while the page is open
    property string name: ""
    onOutChanged: if (out.name) name = out.name
    readonly property bool playing: key === eq.output
    readonly property bool bluetooth: out.kind === "bluetooth"
    // one that never had an output has no sound of its own yet
    readonly property bool hasSound: playing || eq.outputs.some(function (o) { return o.key === page.key })
    // connected, but no sound can go to it
    readonly property var silent: eq.silentOf(key)
    // the quality can only be read from and set on a connected device
    readonly property bool hasQuality: eq.stateKnown && eq.btDev !== null && eq.btDev.addr === key

    allowedOrientations: Orientation.Portrait

    function scrollToQuality() {
        if (!showQuality)
            return
        var item = hasQuality ? quality : noQuality
        var below = item.y + item.height + Theme.paddingLarge - flickable.height
        flickable.contentY = Math.max(0, Math.min(below, item.y))
    }
    // while the page is laid out and comes in; after that the user scrolls
    onStatusChanged: {
        scrollToQuality()
        if (status === PageStatus.Active)
            shown.start()
    }
    Timer {
        id: shown
        interval: 300
        onTriggered: page.showQuality = false
    }

    SilicaFlickable {
        id: flickable
        onContentHeightChanged: page.scrollToQuality()
        anchors.fill: parent
        contentHeight: column.height + Theme.paddingLarge

        PullDownMenu {
            visible: page.bluetooth && !page.out.connected && !page.out.linked && !page.silent
            MenuItem {
                text: "Forget this device's sound"
                onClicked: Remorse.popupAction(page, "Forgetting its sound", function () {
                    eq.forgetSound(page.key)
                    if (pageStack.currentPage === page)
                        pageStack.pop()
                })
            }
        }

        Column {
            id: column
            width: parent.width

            PageHeader { title: page.out.name ? eq.outputName(page.key) : page.name || eq.outputName(page.key) }

            PageText {
                objectName: "deviceState"
                bottomPadding: Theme.paddingLarge
                color: page.silent ? Theme.errorColor : Theme.secondaryHighlightColor
                text: page.silent ? eq.btSilentText(page.silent)
                    : page.playing ? "Playing now. Shape its curve on the first page."
                    : page.out.connected && page.bluetooth ? "Connected. Used when music plays on it."
                    : page.out.linked ? "Connected, but now music goes to: " + eq.outputName(eq.output) + "."
                    : page.bluetooth ? "Used the next time it connects."
                    : page.out.kind === "wired" ? "Used the next time you plug them in."
                                                : "Used when nothing else is connected."
            }

            RestartSound {
                eq: page.eq
                offered: page.eq ? page.eq.restartHelps(page.silent) : false
            }

            PageText {
                objectName: "deviceBattery"
                bottomPadding: Theme.paddingLarge
                text: { var b = eq.batteryText(page.key); return b ? "Battery: " + b : "" }
            }

            ChipRow {
                objectName: "devicePresets"
                visible: page.hasSound
                ids: eq.presetIds
                names: eq.presetNames
                current: page.out.preset || "flat"
                active: eq.eqOn
                onPicked: eq.pickPreset(page.key, id)
            }

            SectionHeader { visible: page.hasSound; text: "Sound enhancer" }
            ChipRow {
                objectName: "deviceEnhancer"
                visible: page.hasSound
                ids: eq.enhancerIds
                names: eq.enhancerNames
                current: page.out.enhancer || "off"
                active: eq.eqOn
                onPicked: eq.pickEnhancer(page.key, id)
            }

            Item { width: 1; height: Theme.paddingLarge }

            PageText {
                visible: !page.bluetooth
                text: page.out.kind === "wired" ? "Wired headphones always get the full sound."
                    : "Speaker protection is always on: deep bass the phone's speaker cannot play is filtered out and peaks are kept lower."
            }

            // ---- only for a Bluetooth device
            PageText {
                id: noQuality
                objectName: "noQuality"
                visible: page.bluetooth && !page.hasQuality
                bottomPadding: Theme.paddingLarge
                text: eq.noQualityText(page.key)
            }
            ComboBox {
                id: quality
                visible: page.hasQuality
                width: parent.width
                label: "Bluetooth quality"
                // what plays, or is being switched to; hidden items count too
                Binding on currentIndex { value: page.hasQuality ? Math.max(0, eq.btLevelIds.indexOf(eq.btDev.level)) : 0 }
                description: page.hasQuality ? eq.btDevText() : ""
                menu: ContextMenu {
                    MenuItem { text: eq.btLevelText("sbc"); onClicked: eq.pickBtLevel("sbc") }
                    MenuItem { text: eq.btLevelText("sbc_xq_453"); onClicked: eq.pickBtLevel("sbc_xq_453"); visible: eq.btLevel("sbc_xq_453") !== null }
                    MenuItem { text: eq.btLevelText("sbc_xq_552"); onClicked: eq.pickBtLevel("sbc_xq_552"); visible: eq.btLevel("sbc_xq_552") !== null }
                }
            }
            TextSwitch {
                visible: page.bluetooth && page.hasSound
                text: "Bluetooth protection"
                description: "Keeps this device from being overdriven: filters out the deepest rumble below about 35 Hz and keeps peaks lower."
                enabled: eq.eqOn
                opacity: enabled ? 1 : 0.5
                automaticCheck: false
                checked: !page.out.noBtProtect
                onClicked: eq.setProtect(page.key, page.out.noBtProtect === true)
            }
            PageText {
                visible: page.bluetooth && page.hasSound
                // stands out while the protection is off
                color: page.out.noBtProtect ? Theme.errorColor : Theme.secondaryHighlightColor
                text: "Warning: with Bluetooth protection off, the full deep bass and peaks go to this device. Small Bluetooth speakers cannot play the deepest bass: at high volume with bass boosts it pushes them beyond their limits, and they can distort, rattle and be damaged for good."
            }
        }
        VerticalScrollDecorator {}
    }
}
