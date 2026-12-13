//go:build !darwin && !windows && !linux

package pluginhost

func defaultOSKeyCustodian() keyCustodian { return nil }
