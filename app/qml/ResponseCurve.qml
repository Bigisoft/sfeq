import QtQuick 2.6
import Sailfish.Silica 1.0

// The equalizer's frequency response, computed with the same RBJ peaking
// filters the sound plugin uses (Q 1.41, 48 kHz), plus the preamp. When
// interactive, drag anywhere in a band's column to set that band's gain.
Item {
    id: root

    property var gains: [0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
    property real preamp: 0
    property bool active: true
    property bool interactive: true
    property bool compact: false          // cover: no grid labels, no dots
    property int dragBand: -1
    // what the curve belongs to: a drag that began on another one ends there
    property string owner
    signal bandChanged(int band, real gain)

    readonly property var freqs: [31, 62, 125, 250, 500, 1000, 2000, 4000, 8000, 16000]
    readonly property var labels: ["31", "62", "125", "250", "500", "1k", "2k", "4k", "8k", "16k"]
    readonly property real range: 15      // dB shown above and below 0
    readonly property real fMin: 20
    readonly property real fMax: 20000
    readonly property real labelH: compact ? 0 : Theme.fontSizeTiny + Theme.paddingSmall
    readonly property real plotH: height - labelH
    readonly property color curveColor: active ? Theme.highlightColor : Theme.secondaryColor

    onGainsChanged: canvas.requestPaint()
    onPreampChanged: canvas.requestPaint()
    onActiveChanged: canvas.requestPaint()
    onWidthChanged: canvas.requestPaint()
    onHeightChanged: canvas.requestPaint()
    onVisibleChanged: if (visible) canvas.requestPaint()
    // the canvas can lose its picture while the app is in the background
    Connections {
        target: Qt.application
        onActiveChanged: if (Qt.application.active) canvas.requestPaint()
    }

    function xOfFreq(f) { return Math.log(f / fMin) / Math.log(fMax / fMin) * width }
    function freqOfX(x) { return fMin * Math.pow(fMax / fMin, x / width) }
    function yOfDb(db) { return plotH / 2 - Math.max(-range, Math.min(range, db)) / range * (plotH / 2) }
    function dbOfY(y) { return (plotH / 2 - y) / (plotH / 2) * range }

    // RBJ peaking biquad magnitude in dB at frequency f
    function peakDb(f, f0, g) {
        if (g === 0)
            return 0
        var fs = 48000, q = 1.41
        var A = Math.pow(10, g / 40), w0 = 2 * Math.PI * f0 / fs
        var alpha = Math.sin(w0) / (2 * q), cw = Math.cos(w0), a0 = 1 + alpha / A
        var b0 = (1 + alpha * A) / a0, b1 = -2 * cw / a0, b2 = (1 - alpha * A) / a0
        var a1 = -2 * cw / a0, a2 = (1 - alpha / A) / a0
        var w = 2 * Math.PI * f / fs, c1 = Math.cos(w), s1 = Math.sin(w), c2 = Math.cos(2 * w), s2 = Math.sin(2 * w)
        var nr = b0 + b1 * c1 + b2 * c2, ni = -(b1 * s1 + b2 * s2)
        var dr = 1 + a1 * c1 + a2 * c2, di = -(a1 * s1 + a2 * s2)
        return 10 * Math.log((nr * nr + ni * ni) / (dr * dr + di * di)) / Math.LN10
    }
    function responseDb(f) {
        var s = preamp
        for (var i = 0; i < 10; i++)
            s += peakDb(f, freqs[i], gains[i] || 0)
        return s
    }

    Canvas {
        id: canvas
        anchors.fill: parent
        // Cooperative (the default): a Threaded canvas on this Qt loses its
        // picture when the app is hidden or the chart scrolls out of view,
        // leaving only the dots and labels
        renderStrategy: Canvas.Cooperative
        onAvailableChanged: if (available) requestPaint()
        onPaint: {
            var ctx = getContext("2d")
            ctx.reset()
            var w = width, h = root.plotH, i
            if (w <= 0 || h <= 0)
                return

            if (!root.compact) {
                // grid: 0 dB strong, +-6 and +-12 faint; one faint line per band
                ctx.lineWidth = 1
                var lines = [-12, -6, 6, 12]
                ctx.strokeStyle = Theme.rgba(Theme.secondaryColor, 0.15)
                for (i = 0; i < lines.length; i++) {
                    ctx.beginPath(); ctx.moveTo(0, root.yOfDb(lines[i])); ctx.lineTo(w, root.yOfDb(lines[i])); ctx.stroke()
                }
                for (i = 0; i < 10; i++) {
                    var bx = root.xOfFreq(root.freqs[i])
                    ctx.beginPath(); ctx.moveTo(bx, 0); ctx.lineTo(bx, h); ctx.stroke()
                }
                ctx.strokeStyle = Theme.rgba(Theme.secondaryColor, 0.4)
                ctx.beginPath(); ctx.moveTo(0, root.yOfDb(0)); ctx.lineTo(w, root.yOfDb(0)); ctx.stroke()
            }

            // curve and the soft fill between it and 0 dB
            var n = Math.max(60, Math.round(w / 4)), pts = []
            for (i = 0; i <= n; i++) {
                var x = i * w / n
                pts.push([x, root.yOfDb(root.responseDb(root.freqOfX(x)))])
            }
            var zero = root.yOfDb(0)
            var grad = ctx.createLinearGradient(0, 0, 0, h)
            grad.addColorStop(0, Theme.rgba(root.curveColor, 0.35))
            grad.addColorStop(0.5, Theme.rgba(root.curveColor, 0.05))
            grad.addColorStop(1, Theme.rgba(root.curveColor, 0.35))
            ctx.fillStyle = grad
            ctx.beginPath(); ctx.moveTo(0, zero)
            for (i = 0; i < pts.length; i++) ctx.lineTo(pts[i][0], pts[i][1])
            ctx.lineTo(w, zero); ctx.closePath(); ctx.fill()

            ctx.strokeStyle = root.curveColor
            ctx.lineWidth = root.compact ? Math.max(2, Theme.paddingSmall / 2) : Math.max(3, Theme.paddingSmall * 0.6)
            ctx.lineJoin = "round"
            ctx.beginPath()
            for (i = 0; i < pts.length; i++) {
                if (i === 0) ctx.moveTo(pts[i][0], pts[i][1]); else ctx.lineTo(pts[i][0], pts[i][1])
            }
            ctx.stroke()
        }
    }

    // band handles
    Repeater {
        model: root.compact ? 0 : 10
        Rectangle {
            readonly property real g: root.gains[index] || 0
            readonly property bool dragging: root.dragBand === index
            width: dragging ? Theme.paddingLarge * 1.6 : Theme.paddingLarge
            height: width
            radius: width / 2
            x: root.xOfFreq(root.freqs[index]) - width / 2
            y: root.yOfDb(root.responseDb(root.freqs[index])) - height / 2
            color: dragging ? root.curveColor : Theme.rgba(Theme.highlightBackgroundColor, 0.9)
            border.color: root.curveColor
            border.width: Math.max(2, Theme.paddingSmall / 3)
            Behavior on width { NumberAnimation { duration: 120 } }
        }
    }

    // frequency labels
    Repeater {
        model: root.compact ? 0 : 10
        Label {
            text: root.labels[index]
            font.pixelSize: Theme.fontSizeTiny
            color: root.dragBand === index ? Theme.highlightColor : Theme.secondaryColor
            x: Math.max(0, Math.min(root.width - width, root.xOfFreq(root.freqs[index]) - width / 2))
            y: root.plotH + Theme.paddingSmall / 2
        }
    }

    // value bubble while dragging
    Rectangle {
        visible: root.dragBand >= 0
        readonly property real bx: root.dragBand >= 0 ? root.xOfFreq(root.freqs[root.dragBand]) : 0
        width: bubbleText.width + 2 * Theme.paddingMedium
        height: bubbleText.height + Theme.paddingSmall
        radius: height / 2
        color: Theme.rgba(Theme.highlightBackgroundColor, 0.85)
        x: Math.max(0, Math.min(root.width - width, bx - width / 2))
        y: Theme.paddingSmall
        Label {
            id: bubbleText
            anchors.centerIn: parent
            font.pixelSize: Theme.fontSizeSmall
            color: Theme.primaryColor
            text: root.dragBand < 0 ? "" : root.labels[root.dragBand] + " Hz  "
                  + ((root.gains[root.dragBand] > 0 ? "+" : "") + root.gains[root.dragBand].toFixed(1)) + " dB"
        }
    }

    // The curve owns gestures that start on it (the page scrolls from
    // anywhere else). Press or drag sets the band under the finger to the
    // finger's level; sliding sideways paints across bands.
    MouseArea {
        anchors.fill: parent
        enabled: root.interactive
        preventStealing: true

        function nearestBand(x) {
            var best = 0, bd = 1e9
            for (var i = 0; i < 10; i++) {
                var d = Math.abs(root.xOfFreq(root.freqs[i]) - x)
                if (d < bd) { bd = d; best = i }
            }
            return best
        }
        property string held
        function apply(x, y) {
            if (held !== root.owner)
                return
            root.dragBand = nearestBand(x)
            var g = Math.round(Math.max(-12, Math.min(12, root.dbOfY(y) - root.preamp)) * 2) / 2
            if (g !== root.gains[root.dragBand])
                root.bandChanged(root.dragBand, g)
        }
        onPressed: { held = root.owner; clearTimer.stop(); root.dragBand = nearestBand(mouse.x) }
        onPositionChanged: apply(mouse.x, mouse.y)
        onClicked: apply(mouse.x, mouse.y)
        onReleased: clearTimer.restart()
        onCanceled: clearTimer.restart()
    }
    Timer { id: clearTimer; interval: 700; onTriggered: root.dragBand = -1 }
}
