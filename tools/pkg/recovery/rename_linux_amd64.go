package recovery

// renameat2Number is Linux amd64 __NR_renameat2, absent from frozen syscall tables.
//
// Example: custody transfers pass RENAME_NOREPLACE to this syscall.
const renameat2Number = 316
