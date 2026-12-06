package store

import (
	"errors"
	"time"
)

// ErrPushFull means the endpoint table is at its cap.
var ErrPushFull = errors.New("too many push endpoints")

// PushEndpoint is a UnifiedPush endpoint registered by a StavStore app.
type PushEndpoint struct {
	URL      string
	Created  time.Time
	Seen     time.Time // last (re-)registration
	LastOK   time.Time // last successful delivery (zero: never)
	Failures int       // consecutive failed deliveries
}

// AddPushEndpoint inserts url, or refreshes its last-seen time. A new url is refused with
// ErrPushFull when max endpoints are already stored.
func (s *Store) AddPushEndpoint(url string, max int) error {
	now := time.Now().Unix()
	res, err := s.db.Exec(`UPDATE push_endpoints SET seen = ? WHERE url = ?`, now, url)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM push_endpoints`).Scan(&count); err != nil {
		return err
	}
	if count >= max {
		return ErrPushFull
	}
	_, err = s.db.Exec(`INSERT INTO push_endpoints(url, created, seen) VALUES(?, ?, ?)`, url, now, now)
	return err
}

// RemovePushEndpoint deletes url; it reports whether a row existed.
func (s *Store) RemovePushEndpoint(url string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM push_endpoints WHERE url = ?`, url)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ClearPushEndpoints deletes every endpoint and returns how many there were.
func (s *Store) ClearPushEndpoints() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM push_endpoints`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PushEndpoints lists all endpoints, oldest first.
func (s *Store) PushEndpoints() ([]PushEndpoint, error) {
	rows, err := s.db.Query(`SELECT url, created, seen, last_ok, failures FROM push_endpoints ORDER BY created, url`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushEndpoint
	for rows.Next() {
		var e PushEndpoint
		var created, seen, lastOK int64
		if err := rows.Scan(&e.URL, &created, &seen, &lastOK, &e.Failures); err != nil {
			return nil, err
		}
		e.Created, e.Seen = time.Unix(created, 0), time.Unix(seen, 0)
		if lastOK > 0 {
			e.LastOK = time.Unix(lastOK, 0)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PushDelivered records a delivery result. A success resets the failure count.
func (s *Store) PushDelivered(url string, ok bool) error {
	if ok {
		_, err := s.db.Exec(`UPDATE push_endpoints SET last_ok = ?, failures = 0 WHERE url = ?`, time.Now().Unix(), url)
		return err
	}
	_, err := s.db.Exec(`UPDATE push_endpoints SET failures = failures + 1 WHERE url = ?`, url)
	return err
}
