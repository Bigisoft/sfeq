import QtQuick 2.6
import Sailfish.Silica 1.0

// A horizontally scrolling row of pill buttons; the current one is filled.
SilicaListView {
    id: root

    property var ids: []
    property var names: []
    property string current: ""
    property bool active: true
    signal picked(string id)

    width: parent ? parent.width : 0
    height: Theme.itemSizeSmall
    orientation: ListView.Horizontal
    spacing: Theme.paddingMedium
    leftMargin: Theme.horizontalPageMargin
    rightMargin: Theme.horizontalPageMargin
    clip: true
    model: names.length
    opacity: active ? 1 : 0.4
    Behavior on opacity { FadeAnimator {} }

    onCurrentChanged: positionTimer.restart()
    Component.onCompleted: positionTimer.restart()
    Timer {
        id: positionTimer
        interval: 50
        onTriggered: { var i = root.ids.indexOf(root.current); if (i >= 0) root.positionViewAtIndex(i, ListView.Contain) }
    }

    delegate: BackgroundItem {
        id: chip
        readonly property bool selected: root.ids[index] === root.current
        width: chipText.width + 2 * Theme.paddingLarge
        height: Theme.itemSizeSmall * 0.72
        anchors.verticalCenter: parent ? parent.verticalCenter : undefined
        enabled: root.active
        highlightedColor: "transparent"
        onClicked: root.picked(root.ids[index])

        Rectangle {
            anchors.fill: parent
            radius: height / 2
            color: chip.selected ? Theme.rgba(Theme.highlightBackgroundColor, chip.down ? 0.7 : 0.5)
                                 : Theme.rgba(Theme.primaryColor, chip.down ? 0.2 : 0.08)
            border.width: chip.selected ? 0 : 1
            border.color: Theme.rgba(Theme.primaryColor, 0.15)
            Behavior on color { ColorAnimation { duration: 150 } }
        }
        Label {
            id: chipText
            anchors.centerIn: parent
            text: root.names[index]
            font.pixelSize: Theme.fontSizeSmall
            color: chip.selected ? Theme.primaryColor : (chip.down ? Theme.highlightColor : Theme.secondaryColor)
        }
    }
}
