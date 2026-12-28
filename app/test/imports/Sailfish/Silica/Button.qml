import QtQuick 2.6
MouseArea {
    property alias text: label.text
    width: Math.max(label.implicitWidth + 2 * Theme.paddingLarge, 8 * Theme.paddingLarge * 2)
    height: Theme.itemSizeExtraSmall
    opacity: enabled ? 1 : 0.4
    Rectangle { anchors.fill: parent; radius: Theme.paddingSmall; color: Theme.rgba(Theme.primaryColor, 0.2) }
    Label { id: label; anchors.centerIn: parent }
}
