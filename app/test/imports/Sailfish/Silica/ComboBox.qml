import QtQuick 2.6
MouseArea {
    id: root
    property string label
    property string description
    property int currentIndex: 0
    property Item menu
    readonly property string value: menu && menu.children[currentIndex] ? menu.children[currentIndex].text : ""
    // what a tap on an entry of the open menu does
    function choose(i) { menu.children[i].clicked(); currentIndex = i }
    height: visible ? Math.max(column.height + 2 * Theme.paddingMedium, Theme.itemSizeSmall) : 0
    Column {
        id: column
        x: Theme.horizontalPageMargin
        width: parent.width - 2 * x
        anchors.verticalCenter: parent.verticalCenter
        Flow {
            width: parent.width
            Label { text: root.label; width: Math.min(implicitWidth + Theme.paddingMedium, parent.width); truncationMode: TruncationMode.Fade }
            Label { text: root.value; width: Math.min(implicitWidth, parent.width); truncationMode: TruncationMode.Fade; color: Theme.highlightColor }
        }
        Label {
            visible: text !== ""
            width: parent.width
            height: implicitHeight + Theme.paddingMedium
            text: root.description
            wrapMode: Text.Wrap
            font.pixelSize: Theme.fontSizeExtraSmall
            color: Theme.secondaryColor
        }
    }
}
