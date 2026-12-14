package runner

// seedResident marks a session resident in a test. The manager keeps one record
// per session, so a test that used to poke three maps now sets one value.
func seedResident(m *Manager, name, id string, stopped bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, _ := m.residentLocked(name)
	r.name = name
	if id != "" {
		r.id = id
	} else if r.id == "" {
		r.id = "id-" + name
	}
	if stopped {
		r.res = residencyStopped
	} else {
		r.res = residencyScheduled
	}
	m.setResidentLocked(r)
}

// stopResident leaves the record alone and only moves its residency, which is what
// an operator pressing Stop does to a session already known.
func stopResident(m *Manager, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, _ := m.residentLocked(name)
	r.name = name
	if r.id == "" {
		r.id = "id-" + name
	}
	r.res = residencyStopped
	m.setResidentLocked(r)
}
