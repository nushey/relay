package process

import (
	"strconv"
	"strings"
)

func parseDescendants(root int, output string) []int {
	children := map[int][]int{}
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		parent, parentErr := strconv.Atoi(fields[1])
		if pidErr != nil || parentErr != nil || pid <= 0 {
			continue
		}
		children[parent] = append(children[parent], pid)
	}
	var found []int
	seen := map[int]bool{root: true}
	for pending := []int{root}; len(pending) != 0; pending = pending[1:] {
		for _, pid := range children[pending[0]] {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			found = append(found, pid)
			pending = append(pending, pid)
		}
	}
	return found
}
