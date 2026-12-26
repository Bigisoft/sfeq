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

            PageHeader { title: "Fine tuning" }

            CompactSlider {
                enabled: eq.eqOn
                owner: eq.output
                label: "Preamp"
                level: eq.preamp
                onMoved: eq.setPreamp(db)
            }

            Item { width: 1; height: Theme.paddingLarge }

            Repeater {
                model: 10
                CompactSlider {
                    width: column.width
                    enabled: eq.eqOn
                    owner: eq.output
                    label: eq.bandNames[index]
                    level: eq.gains[index]
                    onMoved: eq.setGain(index, db)
                }
            }
        }
        VerticalScrollDecorator {}
    }
}
