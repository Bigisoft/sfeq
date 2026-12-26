import QtQuick 2.6
import Sailfish.Silica 1.0

// The button that restarts the sound, what it does, and why it did not.
Column {
    id: root

    property var eq
    property bool offered
    readonly property bool running: eq ? eq.restartingSound : false

    width: parent ? parent.width : 0
    visible: offered || running
    topPadding: Theme.paddingLarge
    bottomPadding: Theme.paddingLarge
    spacing: Theme.paddingMedium

    PageText {
        text: root.running ? "Restarting the sound..." : "The music stops for a few seconds. Press play again afterwards."
    }
    Button {
        objectName: "restartSound"
        anchors.horizontalCenter: parent.horizontalCenter
        text: "Restart sound"
        enabled: !root.running && !(root.eq && root.eq.restartAsked)
        onClicked: root.eq.restartSound()
    }
    PageText {
        objectName: "restartRefused"
        color: Theme.errorColor
        text: root.eq ? root.eq.restartRefused : ""
    }
}
