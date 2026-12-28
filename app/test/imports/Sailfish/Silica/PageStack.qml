import QtQuick 2.6
// push and pop without the animation
Item {
    property var pages: []
    readonly property var currentPage: pages.length > 0 ? pages[pages.length - 1] : null
    property real pageWidth: 1032
    property real pageHeight: 2272
    function push(page, props) {
        var c = page.createObject ? page : Qt.createComponent(page)
        if (c.status === Component.Error)
            throw new Error(c.errorString())
        var p = c.createObject(this, props || {})
        p.width = Qt.binding(function () { return pageWidth })
        p.height = Qt.binding(function () { return pageHeight })
        if (currentPage) { currentPage.status = 0; currentPage.visible = false }
        pages = pages.concat([p])
        p.status = 2
        return p
    }
    function pop() {
        var p = currentPage
        pages = pages.slice(0, -1)
        currentPage.visible = true
        currentPage.status = 2
        p.status = 0
        p.destroy()
    }
}
