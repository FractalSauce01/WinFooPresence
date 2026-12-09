//go:build nomirc

package app

// mircEnabled: built with -tags nomirc, so no mIRC /np script is written.
// nowplaying.txt (np, np_file, np_format) still works.
const mircEnabled = false
