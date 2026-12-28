import QtQuick 2.6
import Sailfish.Silica 1.0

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

            PageHeader { title: "About" }

            PageText {
                bottomPadding: Theme.paddingLarge
                font.pixelSize: Theme.fontSizeSmall
                text: eq.oldPluginText
            }
            RestartSound {
                eq: page.eq
                offered: page.eq ? page.eq.oldPluginText !== "" : false
            }

            PageText {
                color: Theme.secondaryColor
                text: "Works for Sailfish and Android apps on the speaker, on wired or USB headphones and on Bluetooth headphones. The equalizer never changes calls. On the speaker, deep bass it cannot play is always filtered out and peaks are kept lower to protect it; on Bluetooth the same is done for the deepest rumble unless you turn Bluetooth protection off for a device. Every device keeps its own sound."
            }

            // the phone's speaker is always protected: no switch
            PageText {
                topPadding: Theme.paddingLarge
                bottomPadding: Theme.paddingMedium
                font.pixelSize: Theme.fontSizeMedium
                color: Theme.highlightColor
                text: "Speaker protection: always on"
            }
            PageText {
                bottomPadding: Theme.paddingLarge
                text: "Keeps the phone's speaker from being damaged: deep bass it cannot play is filtered out and peaks are kept lower."
            }

            TextSwitch {
                text: "Check for updates"
                description: "Once a day, asks GitHub whether a newer version of this app or of the other add-ons from the same author is out, and shows a notification. Applies to all of them."
                automaticCheck: false
                checked: eq.updateChecks
                onClicked: eq.setUpdateChecks(!eq.updateChecks)
            }
        }
        VerticalScrollDecorator {}
    }
}
