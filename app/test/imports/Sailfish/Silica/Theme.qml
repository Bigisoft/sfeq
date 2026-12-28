pragma Singleton
import QtQuick 2.6

// Sizes of the Jolla Phone 2026 (1032 x 2272, theme_pixel_ratio 1.5),
// measured on a screenshot of the app and the texts' widths in the phone's
// font; paddings and margins are good to about 3 pixels.
QtObject {
    property string fontFamily: ""
    property string fontFamilyHeading: ""
    property real textScale: 1
    property bool light: false // a light ambience
    readonly property real paddingSmall: 11
    readonly property real paddingMedium: 21
    readonly property real paddingLarge: 42
    readonly property real horizontalPageMargin: 48
    readonly property real itemSizeExtraSmall: 105
    readonly property real itemSizeSmall: 120
    readonly property real itemSizeMedium: 150
    readonly property real itemSizeLarge: 165
    readonly property int fontSizeTiny: 30 * textScale
    readonly property int fontSizeExtraSmall: 36 * textScale
    readonly property int fontSizeSmall: 42 * textScale
    readonly property int fontSizeMedium: 48 * textScale
    readonly property int fontSizeLarge: 60 * textScale
    readonly property int fontSizeHuge: 96 * textScale
    readonly property real iconSizeSmall: 48
    readonly property color primaryColor: light ? "#000000" : "#ffffff"
    readonly property color secondaryColor: light ? "#b0000000" : "#b0ffffff"
    readonly property color highlightColor: light ? "#6b5200" : "#ffe27a"
    readonly property color secondaryHighlightColor: light ? "#b06b5200" : "#b0ffe27a"
    readonly property color highlightBackgroundColor: "#d9b310"
    readonly property color errorColor: light ? "#b3261e" : "#ff4d4d"
    function rgba(c, a) { return Qt.rgba(c.r, c.g, c.b, a) }
}
