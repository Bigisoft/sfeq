import QtQuick 2.6
import Sailfish.Silica 1.0

Page {
    property var eq

    allowedOrientations: Orientation.Portrait

    SilicaFlickable {
        anchors.fill: parent
        contentHeight: column.height + Theme.paddingLarge

        Column {
            id: column
            width: parent.width

            PageHeader { title: "Bluetooth" }

            PageText {
                color: Theme.errorColor
                bottomPadding: Theme.paddingLarge
                text: eq.btSilent.map(eq.btSilentText).join("\n")
            }

            PageText {
                visible: eq.btDev === null
                bottomPadding: Theme.paddingLarge
                text: "Bluetooth music quality: every device has its own. Connect one to see what it can play and to choose a level for it."
            }

            // only while a Bluetooth device plays music
            ComboBox {
                visible: eq.btDev !== null
                width: parent.width
                label: "Quality for " + (eq.btDev && eq.btDev.name ? eq.btDev.name : "this device")
                // what plays, or is being switched to; hidden items count too
                Binding on currentIndex { value: eq.btDev ? Math.max(0, eq.btLevelIds.indexOf(eq.btDev.level)) : 0 }
                description: eq.btDevText()
                menu: ContextMenu {
                    MenuItem { text: eq.btLevelText("sbc"); onClicked: eq.pickBtLevel("sbc") }
                    MenuItem { text: eq.btLevelText("sbc_xq_453"); onClicked: eq.pickBtLevel("sbc_xq_453"); visible: eq.btLevel("sbc_xq_453") !== null }
                    MenuItem { text: eq.btLevelText("sbc_xq_552"); onClicked: eq.pickBtLevel("sbc_xq_552"); visible: eq.btLevel("sbc_xq_552") !== null }
                }
            }

            TextSwitch {
                text: "Bluetooth protection"
                description: "Keeps Bluetooth speakers and headphones from being overdriven: filters out the deepest rumble below about 35 Hz and keeps peaks lower. Wired headphones always get the full sound."
                enabled: eq.eqOn
                opacity: enabled ? 1 : 0.5
                automaticCheck: false
                checked: eq.btProtect
                onClicked: eq.setBtProtect(!eq.btProtect)
            }
            PageText {
                // always shown; stands out while the protection is off
                color: eq.btProtect ? Theme.secondaryHighlightColor : Theme.errorColor
                text: "Warning: with Bluetooth protection off, the full deep bass and peaks go to your Bluetooth device. Small Bluetooth speakers cannot play the deepest bass: at high volume with bass boosts it pushes them beyond their limits, and they can distort, rattle and be damaged for good."
            }
        }
        VerticalScrollDecorator {}
    }
}
