package notes

// Used only by the native client to identify a selection to the local service.
func (s *Snapshot) Digest() string { return s.rev }
func (m *Media) LocalPath() string { return m.f.Name() }
