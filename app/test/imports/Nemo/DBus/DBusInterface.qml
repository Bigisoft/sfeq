import QtQuick 2.6
// answers at once from the state the test put into bus
QtObject {
    property string service
    property string path
    property string iface
    property bool signalsEnabled
    function typedCall(method, args, ok, failed) {
        bus.calls = bus.calls.concat([[method].concat(args.map(function (a) { return a.value }))])
        if (!bus.up) { if (failed) failed() }
        else if (ok) ok(method === "RestartSound" ? bus.refusal : JSON.stringify(bus.state))
    }
}
