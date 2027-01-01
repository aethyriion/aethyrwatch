package web

// Routes lists every route that needs a session.
func (s *Server) Routes() (list []string) {
	for _, r := range s.routes() {
		list = append(list, r.pattern)
	}
	return list
}
