import QtQuick 2.6
Text {
    property int truncationMode: 0
    property bool highlighted: false
    font.pixelSize: Theme.fontSizeMedium
    font.family: Theme.fontFamily
    color: Theme.primaryColor
    clip: truncationMode !== 0
}
