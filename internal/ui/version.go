package ui

// Version is the gax release version shown in the status bar and on the About
// page. `task build:app` overrides it with
// -ldflags "-X github.com/amu/gax/internal/ui.Version=<APP_VERSION>" so the
// packaged bundle and the UI cannot disagree; the default must stay equal to
// APP_VERSION in Taskfile.yml.
var Version = "0.1.0"
