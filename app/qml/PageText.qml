import QtQuick 2.6
import Sailfish.Silica 1.0

// A paragraph with the page's margins; an empty one takes no room.
Label {
    x: Theme.horizontalPageMargin
    width: parent ? parent.width - 2 * x : 0
    visible: text.length > 0
    wrapMode: Text.Wrap
    textFormat: Text.PlainText // it may hold the name of a device
    font.pixelSize: Theme.fontSizeExtraSmall
    color: Theme.secondaryHighlightColor
}
