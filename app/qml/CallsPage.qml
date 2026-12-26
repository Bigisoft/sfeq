import QtQuick 2.6
import Sailfish.Silica 1.0

Page {
    id: page

    property var eq

    allowedOrientations: Orientation.Portrait
    // closed in the middle of a drag: the level follows the service again
    Component.onDestruction: if (eq) eq.callMusicDragging = false

    SilicaFlickable {
        anchors.fill: parent
        contentHeight: column.height + Theme.paddingLarge

        Column {
            id: column
            width: parent.width

            PageHeader { title: "Calls" }

            // only while an app call runs, like the top menu slider
            Slider {
                id: callMusicSlider
                objectName: "callMusic"
                visible: eq.appCall
                width: parent.width
                minimumValue: 0
                maximumValue: 100
                stepSize: 1
                Binding on value { value: eq.callMusicLevel >= 0 ? eq.callMusicLevel : 100; when: !callMusicSlider.down }
                valueText: Math.round(value) + "%"
                onValueChanged: if (down) eq.setCallMusic(Math.round(value))
                onDownChanged: {
                    eq.callMusicDragging = down
                    if (!down && Math.round(value) !== eq.callMusicLevel) eq.setCallMusic(Math.round(value))
                }
            }

            PageText {
                visible: eq.appCall
                horizontalAlignment: Text.AlignHCenter
                bottomPadding: Theme.paddingLarge
                text: "Music during call, % of its normal volume (the volume keys set the voices)"
            }

            ComboBox {
                id: appMicBox
                width: parent.width
                label: "Microphone in app calls"
                readonly property var ids: ["", "headset"]
                Binding on currentIndex { value: Math.max(0, appMicBox.ids.indexOf(eq.appCallMic)) }
                description: "For calls in Android apps (Discord, Teams, ...) with Bluetooth headphones. Phone: the phone's microphone, the headphones keep the best sound. Headphones: the headphones' microphone, in call quality while the call lasts; music returns to full quality after the call."
                menu: ContextMenu {
                    MenuItem { text: "Phone (best sound)"; onClicked: eq.setAppCallMic("") }
                    MenuItem { text: "Headphones (call quality)"; onClicked: eq.setAppCallMic("headset") }
                }
            }

            TextSwitch {
                text: "Bluetooth HD voice"
                description: "Calls on Bluetooth headphones in wideband (16 kHz) instead of 8 kHz, when the headphones support it: clearer voices both ways."
                             + (eq.hdVoiceMissing ? " Not available on this phone."
                                : eq.hdVoiceRefused ? " This phone's audio chip did not accept it: calls stay at 8 kHz."
                                : eq.hdVoicePending ? " Restart the sound to apply the change." : "")
                automaticCheck: false
                enabled: !eq.hdVoiceMissing || eq.hdVoice // off is always possible
                checked: eq.hdVoice
                onClicked: eq.setHdVoice(!eq.hdVoice)
            }

            PageText {
                topPadding: Theme.paddingMedium
                font.pixelSize: Theme.fontSizeSmall
                text: eq.callRulesText
            }
            RestartSound {
                eq: page.eq
                offered: page.eq ? page.eq.callRulesText !== "" || page.eq.hdVoicePending && !page.eq.hdVoiceMissing && !page.eq.hdVoiceRefused : false
            }
        }
        VerticalScrollDecorator {}
    }
}
