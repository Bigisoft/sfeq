import QtQuick 2.6
Label {
    x: Theme.horizontalPageMargin
    width: parent.width - 2 * x
    height: Theme.itemSizeSmall
    topPadding: Theme.paddingMedium
    verticalAlignment: Text.AlignVCenter
    horizontalAlignment: Text.AlignRight
    font.pixelSize: Theme.fontSizeSmall
    color: Theme.highlightColor
}
