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
        text: root.running ? "Restarting the sound..."
            : "Music stops for a few seconds, the phone stays on. Press play again afterwards."
              + (root.eq && root.eq.soundDevice ? " First disconnect " + root.eq.soundDevice + ", then tap the button, then connect it again." : "")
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
