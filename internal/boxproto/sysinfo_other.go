//go:build !unix

package boxproto

func diskUsage(string) (uint64, uint64) {
	return 0, 0
}

func memUsage() (uint64, uint64) {
	return 0, 0
}
