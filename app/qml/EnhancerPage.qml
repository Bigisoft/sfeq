import QtQuick 2.6
import Sailfish.Silica 1.0

Page {
    property var eq

    allowedOrientations: Orientation.Portrait

    SilicaFlickable {
        anchors.fill: parent
        contentHeight: column.height + Theme.paddingLarge

        Column {
            id: column
            width: parent.width

            PageHeader { title: "Sound enhancer" }

            ChipRow {
                ids: eq.enhancerIds
                names: eq.enhancerNames
                current: eq.enhancer
                active: eq.eqOn
                onPicked: eq.applyEnhancer(id)
            }
            SteadyText {
                x: Theme.horizontalPageMargin
                width: parent.width - 2 * x
                color: Theme.secondaryHighlightColor
                texts: eq.enhancerIds.map(function (id) { return hint(id) })
                text: hint(eq.enhancer)
                function hint(id) {
                    return id === "custom" ? "Your own mix of the three settings below." : eq.enhancerHints[id] || ""
                }
            }

            Item { width: 1; height: Theme.paddingLarge }

            Repeater {
                model: [["Stereo width", "stereoWidth"], ["Bass enhancement", "bass"], ["Loudness", "loudness"]]
                Slider {
                    id: enhSlider
                    width: column.width
                    enabled: eq.eqOn
                    opacity: enabled ? 1 : 0.5
                    label: modelData[0]
                    minimumValue: 0
                    maximumValue: 100
                    stepSize: 5
                    // a plain value binding is lost after a drag; this one
                    // also follows presets and enhancer modes afterwards
                    Binding on value { value: eq[modelData[1]]; when: !enhSlider.down }
                    valueText: Math.round(value) + "%"
                    // a drag that began on another output ends there
                    property var held: null
                    function move() { if (held === null || held === eq.output) eq.setEnhance(index, value) }
                    onValueChanged: if (down) move()
                    onDownChanged: {
                        if (down) {
                            held = eq.output
                            return
                        }
                        if (value !== eq[modelData[1]])
                            move()
                        held = null
                    }
                }
            }
        }
        VerticalScrollDecorator {}
    }
}
