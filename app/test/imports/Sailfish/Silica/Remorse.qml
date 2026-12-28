pragma Singleton
import QtQuick 2.6
// acts at once
QtObject {
    function popupAction(page, text, action) { action() }
}
