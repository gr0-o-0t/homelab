package logs

import (
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func collect(t *testing.T, ch <-chan string) []string {
	t.Helper()
	var lines []string
	timeout := time.After(10 * time.Second)
	for {
		select {
		case l, ok := <-ch:
			if !ok {
				return lines
			}
			lines = append(lines, l)
		case <-timeout:
			t.Fatalf("stream did not end; got %d lines", len(lines))
		}
	}
}

// A log line longer than bufio.Scanner's 64 KiB default must not end the
// stream: the lines after it still arrive.
func TestLogStream_LongLine(t *testing.T) {
	ch, stop := startLogStream([]string{"sh", "-c", `head -c 100000 /dev/zero | tr '\0' a; echo; echo after`})
	defer stop()
	lines := collect(t, ch)
	require.NotEmpty(t, lines)
	assert.Equal(t, "after", lines[len(lines)-1])
}

// Stopping the viewer kills the whole process group: `homelab logs` runs
// `docker service logs -f` below it, which must not outlive the viewer.
func TestLogStream_StopKillsGrandchildren(t *testing.T) {
	ch, stop := startLogStream([]string{"sh", "-c", `sleep 300 & echo $!; wait`})
	var first string
	select {
	case first = <-ch:
	case <-time.After(10 * time.Second):
		t.Fatal("no pid line")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(first))
	require.NoError(t, err)
	stop()
	assert.Eventually(t, func() bool { return !alive(pid) }, 10*time.Second, 20*time.Millisecond,
		"the grandchild (sleep) outlived the viewer")
	if alive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// alive reports whether pid is running. A zombie counts as dead: the killed
// grandchild is orphaned to PID 1, and in a container whose PID 1 never reaps
// (act_runner's job containers) it stays a zombie that kill(pid, 0) still sees.
func alive(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// The state follows the parenthesised command name, which may hold spaces.
	rest := string(stat[strings.LastIndexByte(string(stat), ')')+1:])
	return !strings.HasPrefix(strings.TrimSpace(rest), "Z")
}
