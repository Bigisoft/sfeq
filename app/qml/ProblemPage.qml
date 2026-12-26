import QtQuick 2.6
import Sailfish.Silica 1.0

// The full text behind the header's status line. It stays up to date, and
// closes when nothing is wrong any more.
Page {
    id: page

    property var eq
    readonly property var problems: eq ? eq.problems : []

    allowedOrientations: Orientation.Portrait

    function heading(p) { return p.text ? (p.name || "") + p.title : "Equalizer" }
    function closeWhenSolved() {
        if (status === PageStatus.Active && problems.length === 0)
            pageStack.pop()
    }
    onProblemsChanged: closeWhenSolved()
    onStatusChanged: closeWhenSolved()

    SilicaFlickable {
        anchors.fill: parent
        contentHeight: column.height + Theme.paddingLarge

        Column {
            id: column
            width: parent.width

            PageHeader { title: page.problems.length > 0 ? page.heading(page.problems[0]) : "" }

            Repeater {
                model: page.problems
                Column {
                    width: column.width
                    SectionHeader { visible: index > 0; text: page.heading(modelData) }
                    PageText {
                        font.pixelSize: Theme.fontSizeMedium
                        color: modelData.error ? Theme.errorColor : Theme.highlightColor
                        text: modelData.text || modelData.title
                    }
                }
            }

            RestartSound {
                eq: page.eq
                offered: page.problems.some(function (p) { return p.restart === true })
            }
        }
        VerticalScrollDecorator {}
    }
}
