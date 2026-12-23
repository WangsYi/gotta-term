//go:build !windows

package voice

import "fmt"

type SystemMic struct{}

func NewSystemMic() *SystemMic              { return &SystemMic{} }
func (m *SystemMic) Name() string           { return "System Microphone" }
func (m *SystemMic) Start(func([]int16)) error { return fmt.Errorf("system microphone capture is currently implemented on Windows") }
func (m *SystemMic) Stop() ([]int16, error) { return nil, nil }
