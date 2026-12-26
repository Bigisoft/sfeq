import QtQuick 2.6
// the height as Silica computes it: with a value text above and a label
// below the groove, or one item without them
MouseArea {
    id: root
    property real minimumValue: 0
    property real maximumValue: 1
    property real stepSize: 0
    property real value: 0
    property string valueText
    property string label
    property bool down: pressed
    property real leftMargin: 129
    property real rightMargin: 129
    readonly property real part: (value - minimumValue) / (maximumValue - minimumValue)
    readonly property real aboveGroove: (valueText ? Theme.fontSizeHuge * 0.984 : 34) + 26
    readonly property real textHeight: label ? aboveGroove + 2 * Theme.paddingMedium + labelText.implicitHeight : aboveGroove + 60
    readonly property real grooveY: (height - textHeight) / 2 + aboveGroove
    implicitHeight: textHeight
    function setAt(x) {
        var v = minimumValue + Math.max(0, Math.min(1, (x - leftMargin) / (width - leftMargin - rightMargin))) * (maximumValue - minimumValue)
        value = stepSize > 0 ? Math.round(v / stepSize) * stepSize : v
    }
    preventStealing: true
    onPositionChanged: setAt(mouse.x)
    onReleased: setAt(mouse.x)
    Rectangle { x: root.leftMargin; y: root.grooveY - 2; width: root.width - x - root.rightMargin; height: 4; color: "#50ffffff" }
    Rectangle { x: root.leftMargin; y: root.grooveY - 3; width: (root.width - x - root.rightMargin) * root.part; height: 6; color: "white" }
    Rectangle { x: root.leftMargin + (root.width - root.leftMargin - root.rightMargin) * root.part - 13; y: root.grooveY - 13; width: 26; height: 26; radius: 13 }
    Label {
        visible: root.valueText !== ""
        text: root.valueText
        font.pixelSize: Theme.fontSizeLarge
        x: Math.max(Theme.paddingMedium, Math.min(parent.width - width - Theme.paddingMedium, root.leftMargin + (root.width - root.leftMargin - root.rightMargin) * root.part - width / 2))
        anchors { bottom: parent.top; bottomMargin: -(root.grooveY - 32) }
    }
    Label {
        id: labelText
        visible: root.label !== ""
        text: root.label
        color: Theme.secondaryColor
        font.pixelSize: Theme.fontSizeSmall
        width: Math.min(implicitWidth, parent.width - 2 * Theme.paddingMedium)
        clip: true
        anchors.horizontalCenter: parent.horizontalCenter
        y: root.grooveY + Theme.paddingMedium
    }
}
