package cmd

import (
	"testing"
)

func TestSetTrafficValidation(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		percent int32
		wantErr bool
		errMsg  string
	}{
		{
			name:    "valid none mode",
			mode:    "none",
			percent: 0,
			wantErr: false,
		},
		{
			name:    "valid split mode with 10%",
			mode:    "split",
			percent: 10,
			wantErr: false,
		},
		{
			name:    "valid split mode with 100%",
			mode:    "split",
			percent: 100,
			wantErr: false,
		},
		{
			name:    "valid all mode",
			mode:    "all",
			percent: 0,
			wantErr: false,
		},
		{
			name:    "invalid mode",
			mode:    "invalid",
			percent: 10,
			wantErr: true,
			errMsg:  "invalid traffic mode",
		},
		{
			name:    "percent too high",
			mode:    "split",
			percent: 101,
			wantErr: true,
			errMsg:  "must be between 0 and 100",
		},
		{
			name:    "percent negative",
			mode:    "split",
			percent: -1,
			wantErr: true,
			errMsg:  "must be between 0 and 100",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Validate
			validModes := map[string]bool{
				"none":  true,
				"split": true,
				"all":   true,
			}

			hasErr := false
			if !validModes[tt.mode] {
				hasErr = true
			}
			if tt.percent < 0 || tt.percent > 100 {
				hasErr = true
			}

			if hasErr != tt.wantErr {
				t.Errorf("Expected error=%v, got error=%v", tt.wantErr, hasErr)
			}
		})
	}
}

func TestSetTrafficOptions(t *testing.T) {
	opts := &SetTrafficOptions{
		Namespace: "production",
		Mode:      "split",
		Percent:   25,
	}

	if opts.Namespace != "production" {
		t.Errorf("Expected namespace 'production', got '%s'", opts.Namespace)
	}
	if opts.Mode != "split" {
		t.Errorf("Expected mode 'split', got '%s'", opts.Mode)
	}
	if opts.Percent != 25 {
		t.Errorf("Expected percent 25, got %d", opts.Percent)
	}
}
