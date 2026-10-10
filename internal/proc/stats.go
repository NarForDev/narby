package proc

import "time"

// Info is one process's resource use as the OS reports it.
type Info struct {
	PID  int    `json:"pid"`
	PPID int    `json:"ppid"`
	Name string `json:"name"`
	// CPU is the processor time used since the process started, user and
	// system together. It is a total, not a current rate.
	CPU time.Duration `json:"cpu_ns"`
	// Memory is the resident set (the working set on Windows), in bytes.
	Memory uint64 `json:"memory_bytes"`
}

// Inspect returns the process root and every descendant still running,
// root first. Parent ids come from the OS process table, so a descendant
// whose parent has exited is no longer found.
func Inspect(root int) ([]Info, error) {
	all, err := list()
	if err != nil {
		return nil, err
	}
	tree := descendants(all, root)
	fill(tree)
	return tree, nil
}

// descendants returns root's entry and those of its descendants in all,
// parents before children.
func descendants(all []Info, root int) []Info {
	children := map[int][]Info{}
	var tree []Info
	for _, p := range all {
		if p.PID == root {
			tree = append(tree, p)
		} else if p.PPID != p.PID {
			children[p.PPID] = append(children[p.PPID], p)
		}
	}
	if len(tree) == 0 {
		return nil
	}
	seen := map[int]bool{root: true}
	for i := 0; i < len(tree); i++ {
		for _, c := range children[tree[i].PID] {
			if !seen[c.PID] { // pid reuse can make the table cyclic
				seen[c.PID] = true
				tree = append(tree, c)
			}
		}
	}
	return tree
}
