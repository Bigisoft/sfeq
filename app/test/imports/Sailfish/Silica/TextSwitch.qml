import QtQuick 2.6
MouseArea {
    property alias text: label.text
    property alias description: desc.text
    property bool checked: false
    property bool automaticCheck: true
    width: parent.width
    implicitHeight: Math.max(Theme.itemSizeSmall, desc.y + desc.height)
    onClicked: if (automaticCheck) checked = !checked
    Rectangle {
        x: label.x / 2; y: (Theme.itemSizeSmall - height) / 2
        width: 26; height: 26; radius: 13; color: parent.checked ? "white" : "#50ffffff"
    }
    Label {
        id: label
        x: Theme.horizontalPageMargin - Theme.paddingLarge + Theme.itemSizeExtraSmall
        y: (Theme.itemSizeSmall - height) / 2
        width: parent.width - x - Theme.horizontalPageMargin
    }
    Label {
        id: desc
        x: label.x; y: label.y + label.height
        width: label.width
        height: text.length ? implicitHeight + Theme.paddingMedium : 0
        wrapMode: Text.Wrap
        font.pixelSize: Theme.fontSizeExtraSmall
        color: Theme.secondaryColor
    }
}
