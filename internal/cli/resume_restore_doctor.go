// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/cameronsjo/forgectl/internal/exec"
	"github.com/cameronsjo/forgectl/internal/resume/restore"
	"github.com/cameronsjo/forgectl/internal/surface/hcadapter"
)

// restoreDoctorTimeout bounds the doctor's hc reads.
const restoreDoctorTimeout = 10 * time.Second

// restoreWritersForDoctor is the doctor's resume restore check: the same
// reads as resume restore --check. Without hc and herdr-app, or with no core
// running, it returns an error the doctor shows as skipped.
func restoreWritersForDoctor(ctx context.Context) ([]restore.WriterStatus, error) {
	hcPath, _, err := restoreTools()
	if err != nil {
		return nil, err
	}
	if !hcadapter.CoreSocketExists(os.Getenv) {
		return nil, errors.New("no hc core is running")
	}
	hc, err := hcadapter.New(exec.NewOSSensitiveRunner(), hcPath, os.Getenv)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, restoreDoctorTimeout)
	defer cancel()
	terms, err := collectTerminals(ctx, hc)
	if err != nil {
		return nil, err
	}
	return restore.CheckWriters(terms), nil
}
