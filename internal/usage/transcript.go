package usage

// maxLineBytes bounds one transcript line. Lines routinely exceed bufio's 64 KB
// default because a turn embeds tool results, and a too-small buffer would fail
// the scan on exactly the busiest sessions.
const maxLineBytes = 16 << 20
