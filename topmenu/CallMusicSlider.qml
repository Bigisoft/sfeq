import QtQuick 2.0
import Sailfish.Silica 1.0
import com.jolla.settings 1.0
import Sailfish.Silica.private 1.0
import Nemo.DBus 2.0
import org.nemomobile.lipstick 0.1

// Top menu slider for the music level during app calls (Discord, Teams,
// ...), in % of the normal music volume: the volume keys set the voices in
// an app call, this sets the music. Shown only while an app call runs. It
// stays in the menu and only folds to zero height (never visible: false on
// the menu item itself), so the menu's grid keeps the same items. Asks the
// service only while the top menu is open.
SettingsControl {
    id: root

    property bool inCall
    readonly property bool menuOpen: Lipstick.compositor.topMenuLayer.active

    contentHeight: inCall ? slider.height : 0
    enabled: inCall
    opacity: inCall ? 1.0 : 0.0
    onMenuOpenChanged: if (menuOpen) refresh()

    function refresh() {
        svc.typedCall("State", [], function (json) {
            var s
            try { s = JSON.parse(json) } catch (e) { return }
            root.inCall = s.appCall === true
            if (!slider.down && s.callMusicLevel >= 0)
                slider.value = s.callMusicLevel
        }, function () { root.inCall = false })
    }

    DBusInterface {
        id: svc
        service: "org.sfeq"
        path: "/org/sfeq"
        iface: "org.sfeq"
    }
    Timer {
        id: sendTimer
        interval: 120
        onTriggered: svc.typedCall("SetCallMusic", [{ "type": "i", "value": Math.round(slider.value) }])
    }
    Timer {
        interval: 2000
        repeat: true
        running: root.menuOpen
        onTriggered: root.refresh()
    }

    SettingsSlider {
        id: slider

        width: root.width
        // the same value label, size and spacing as Jolla's volume sliders
        height: implicitHeight + valueLabel.height + Theme.paddingSmall
        visible: root.inCall
        label: "Music during call"
        minimumValue: 0
        maximumValue: 100
        stepSize: 1
        value: 100
        // at most every 120 ms while dragging (restarting the timer on every
        // move would hold the value back until the finger stops), and the
        // final value on release
        onValueChanged: if (down && !sendTimer.running) sendTimer.start()
        onDownChanged: if (!down) sendTimer.restart()
        onPressAndHold: {
            slider.cancel()
            root.openMenu()
        }

        SliderValueLabel {
            id: valueLabel
            parent: slider
            slider: slider
            text: Math.round(slider.value) + "%"
            scale: slider.pressed ? Theme.fontSizeLarge / Theme.fontSizeMedium : 1.0
            font.pixelSize: Theme.fontSizeMedium
        }
    }
}
