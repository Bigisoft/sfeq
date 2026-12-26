import QtQuick 2.6
import Sailfish.Silica 1.0

// Label, slider and value in one line: half as high as a slider with its
// texts above and below, and still a full item to touch.
Item {
    id: root

    property string label
    property real level: 0         // dB, as set
    signal moved(real db)
    // what the level belongs to: a drag that began on another one ends there
    property string owner
    property var held: null
    function move(db) { if (held === null || held === owner) moved(db) }

    width: parent ? parent.width : 0
    height: Theme.itemSizeSmall
    opacity: enabled ? 1 : 0.5

    TextMetrics { id: labelSize; font: labelText.font; text: "Preamp" }
    TextMetrics { id: valueSize; font: valueText.font; text: "+12.0 dB" }

    Label {
        id: labelText
        x: Theme.horizontalPageMargin
        width: Math.ceil(labelSize.width) + Theme.paddingSmall
        anchors.verticalCenter: parent.verticalCenter
        font.pixelSize: Theme.fontSizeSmall
        color: slider.down ? Theme.highlightColor : Theme.primaryColor
        text: root.label
    }
    Slider {
        id: slider
        anchors { left: labelText.right; right: valueText.left; verticalCenter: parent.verticalCenter }
        height: parent.height
        leftMargin: Theme.paddingLarge
        rightMargin: Theme.paddingLarge
        minimumValue: -12
        maximumValue: 12
        stepSize: 0.5
        // a plain value binding is lost after a drag; this one also follows
        // presets, the curve, the headroom tip and Reset afterwards
        Binding on value { value: root.level; when: !slider.down }
        onValueChanged: if (down) root.move(value)
        onDownChanged: {
            if (down) {
                root.held = root.owner
                return
            }
            if (value !== root.level)
                root.move(value)
            root.held = null
        }
    }
    Label {
        id: valueText
        anchors { right: parent.right; rightMargin: Theme.horizontalPageMargin; verticalCenter: parent.verticalCenter }
        width: Math.ceil(valueSize.width) + Theme.paddingSmall
        horizontalAlignment: Text.AlignRight
        font.pixelSize: Theme.fontSizeSmall
        color: slider.down ? Theme.highlightColor : Theme.secondaryHighlightColor
        text: (slider.value > 0 ? "+" : "") + slider.value.toFixed(1) + " dB"
    }
}
