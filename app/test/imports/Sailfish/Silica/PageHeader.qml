import QtQuick 2.6
Item {
    property alias title: label.text
    width: parent.width
    height: Math.max(Theme.itemSizeLarge, label.y + label.height + Theme.paddingMedium)
    Label {
        id: label
        // below the camera cutout
        y: Math.max(66, Math.floor((Theme.itemSizeLarge - height) / 2))
        width: Math.min(implicitWidth, parent.width - 2 * Theme.horizontalPageMargin)
        anchors { right: parent.right; rightMargin: Theme.horizontalPageMargin }
        font.pixelSize: Theme.fontSizeLarge
        font.family: Theme.fontFamilyHeading
        color: Theme.highlightColor
        truncationMode: TruncationMode.Fade
    }
}
