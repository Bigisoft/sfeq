import QtQuick 2.6
QtObject {
    property string key
    property var defaultValue
    property var value: bus.conf[key] === undefined ? defaultValue : bus.conf[key]
}
