import QtQuick 2.6
import Sailfish.Silica 1.0

// A row that shows what is set and opens the page to change it. A long
// device name is cut, never the values behind it.
BackgroundItem {
    id: root

    property string title
    property string name: ""       // shown first, cut when it is too long
    property string value: ""      // always shown whole

    width: parent ? parent.width : 0
    height: titleLabel.height + valueLabel.height + 2 * titleLabel.y

    Label {
        id: titleLabel
        x: Theme.horizontalPageMargin
        y: Math.round(Theme.paddingMedium * 0.9)
        width: arrow.x - x - Theme.paddingMedium
        truncationMode: TruncationMode.Fade
        color: root.highlighted ? Theme.highlightColor : Theme.primaryColor
        textFormat: Text.PlainText
        text: root.title
    }
    Label {
        id: nameLabel
        x: titleLabel.x
        anchors.top: titleLabel.bottom
        width: Math.min(implicitWidth, Math.max(0, titleLabel.width - valueLabel.implicitWidth))
        truncationMode: TruncationMode.Fade
        font.pixelSize: Theme.fontSizeExtraSmall
        color: Theme.secondaryHighlightColor
        textFormat: Text.PlainText
        text: root.name
    }
    Label {
        id: valueLabel
        anchors { top: titleLabel.bottom; left: nameLabel.right }
        width: Math.min(implicitWidth, titleLabel.width)
        truncationMode: TruncationMode.Fade
        font.pixelSize: Theme.fontSizeExtraSmall
        color: Theme.secondaryHighlightColor
        textFormat: Text.PlainText
        text: root.value
    }
    Image {
        id: arrow
        anchors { right: parent.right; rightMargin: Theme.horizontalPageMargin; verticalCenter: parent.verticalCenter }
        width: Theme.iconSizeSmall; height: width
        sourceSize.width: width; sourceSize.height: height
        source: "image://theme/icon-m-right?" + (root.highlighted ? Theme.highlightColor : Theme.secondaryColor)
    }
}
