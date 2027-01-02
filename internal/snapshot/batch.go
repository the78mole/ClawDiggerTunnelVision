package snapshot

// maxBatch is how much content is in memory at once, in bytes. A single file can have more.
const maxBatch = 16_000_000

// Each gives the content of several regular files, one after the other. Only some of them are in memory at the same time.
// Others are left out, and names with a line break.
func (s *Snapshot) Each(paths []string, do func(path string, data []byte)) error {
	tree, err := s.Tree()
	if err != nil {
		return err
	}
	for len(paths) > 0 {
		count, size := 0, 0
		for count < len(paths) && (count == 0 || size+tree[paths[count]].Size <= maxBatch) {
			size += tree[paths[count]].Size
			count++
		}
		contents, err := s.Contents(paths[:count])
		if err != nil {
			return err
		}
		for _, path := range paths[:count] {
			if data, ok := contents[path]; ok {
				do(path, data)
			}
		}
		paths = paths[count:]
	}
	return nil
}
