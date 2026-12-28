import QtQuick 2.6
Item {
    property var initialPage
    property var cover
    Component.onCompleted: { pageStack.parent = this; pageStack.push(initialPage) }
}
