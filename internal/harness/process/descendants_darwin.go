package process

import "os/exec"

func descendants(root int) []int {
	output, _ := exec.Command("ps", "-Ao", "pid=,ppid=").Output()
	return parseDescendants(root, string(output))
}
