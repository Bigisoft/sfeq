import QtQuick 2.6
MouseArea {
    property bool checked: false
    property bool automaticCheck: true
    width: Theme.itemSizeMedium; height: width
    onClicked: if (automaticCheck) checked = !checked
    Rectangle { anchors.centerIn: parent; width: 26; height: 26; radius: 13; color: parent.checked ? "white" : "#50ffffff" }
}
