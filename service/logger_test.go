package service_test

import "github.com/IceWhaleTech/CasaOS-Common/utils/logger"

// Background goroutines outlive the test that started them and log, so the logger is set up once for the whole
// package rather than inside tests.
func init() {
	logger.LogInitConsoleOnly()
}
