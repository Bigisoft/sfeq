import QtQuick 2.6
import Sailfish.Silica 1.0

// Every output with the sound it keeps; a row opens its page.
Page {
    id: page

    property var eq

    allowedOrientations: Orientation.Portrait

    SilicaFlickable {
        anchors.fill: parent
        contentHeight: column.height + Theme.paddingLarge

        Column {
            id: column
            width: parent.width

            PageHeader { title: "Devices" }

            PageText {
                color: Theme.errorColor
                bottomPadding: Theme.paddingLarge
                text: eq.btSilent.map(eq.btSilentText).join("\n")
            }
            RestartSound {
                eq: page.eq
                offered: page.eq ? page.eq.btSilent.length > 0 : false
            }

            SectionHeader { text: "Playing now" }
            ValueRow {
                objectName: "playingDevice"
                title: eq.outputName(eq.output)
                value: eq.soundText(eq.output)
                onClicked: eq.openPage("DevicePage.qml", { "key": eq.output })
            }

            SectionHeader { text: "Other devices" }
            Repeater {
                // the keys only: a changed sound must not build the rows anew
                model: eq.otherKeys
                ValueRow {
                    width: column.width
                    title: eq.outputName(modelData)
                    value: eq.soundText(modelData)
                    onClicked: eq.openPage("DevicePage.qml", { "key": modelData })
                }
            }

            PageText {
                topPadding: Theme.paddingLarge
                text: "Every device keeps its own sound. A new one starts with the sound you are using."
            }

            TextSwitch {
                objectName: "btQuality"
                visible: !eq.limited
                text: "Bluetooth quality"
                description: "Lets you choose a higher quality for a Bluetooth device. When off, the equalizer never changes it."
                automaticCheck: false
                enabled: eq.serviceUp
                checked: eq.btQuality
                onClicked: eq.setBtQuality(!eq.btQuality)
            }
        }
        VerticalScrollDecorator {}
    }
}
