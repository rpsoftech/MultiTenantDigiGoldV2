package sip

import "context"

// Process runs one run through the scheduler, for tests that need to meet a run another worker already finished.
func (s *Service) Process(ctx context.Context, tenantID int64, runUUID string) (string, error) {
	return s.process(ctx, tenantID, runUUID)
}
