import QtQuick 2.6
MouseArea {
    property bool down: pressed && containsMouse
    property bool highlighted: down
    property color highlightedColor: Theme.rgba(Theme.highlightBackgroundColor, 0.3)
    width: parent ? parent.width : 0
    implicitHeight: Theme.itemSizeSmall
    Rectangle { anchors.fill: parent; color: parent.highlighted ? parent.highlightedColor : "transparent" }
}
