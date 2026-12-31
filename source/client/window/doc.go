// Package window draws the sync app's window without a toolkit: it speaks the X11 protocol itself (on a Wayland
// desktop through XWayland, which KDE and GNOME both start), reads the system's TrueType fonts, and draws the few
// kinds of control the app has.  Nothing outside Go's standard library is used.
package window
