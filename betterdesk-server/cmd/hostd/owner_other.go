//go:build windows

package main

import "os"

// Windows keeps managed file access on NTFS ACLs inherited from the
// installer-owned directories, so the daemon has no uid/gid to preserve or
// apply. New files inherit the target directory's DACL.
func fileOwnership(info os.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }

func applyOwnership(path string, uid, gid int) {}

func serviceGroupGID(name string) int { return -1 }
