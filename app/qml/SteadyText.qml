import QtQuick 2.6
import Sailfish.Silica 1.0

// A text that changes without moving what is below it: always as high as
// the highest of all the texts it can show.
Item {
    id: root

    property var texts: []
    property alias text: label.text
    property alias color: label.color
    property alias horizontalAlignment: label.horizontalAlignment

    height: {
        var h = label.implicitHeight
        for (var i = 0; i < all.count; i++) {
            var it = all.itemAt(i)
            if (it)
                h = Math.max(h, it.implicitHeight)
        }
        return h
    }

    Repeater {
        id: all
        model: root.texts
        Label {
            visible: false
            width: root.width
            wrapMode: Text.Wrap
            font.pixelSize: label.font.pixelSize
            text: modelData
        }
    }
    Label {
        id: label
        width: parent.width
        wrapMode: Text.Wrap
        font.pixelSize: Theme.fontSizeExtraSmall
    }
}
