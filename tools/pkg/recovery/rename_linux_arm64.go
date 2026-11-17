package recovery

import "syscall"

// renameat2Number is the Linux arm64 atomic no-replace rename syscall.
//
// Example: custody transfers pass RENAME_NOREPLACE to this syscall.
const renameat2Number = syscall.SYS_RENAMEAT2
