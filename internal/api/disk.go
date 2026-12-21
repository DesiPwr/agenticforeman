package api

// InboxDisk is the inbox kind of the run's free disk space, on the host and
// in Docker, as its latest resource sample read it.
const InboxDisk = "disk"

// InboxLowDisk is the inbox kind of a ticket whose stack or check waits for
// disk space; its Reason says how much is free.
const InboxLowDisk = "low_disk"
