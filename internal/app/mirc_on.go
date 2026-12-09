//go:build !nomirc

package app

// mircEnabled: this build writes the mIRC /np script (<program>-np.mrc).
// Build with -tags nomirc to leave it out.
const mircEnabled = true
