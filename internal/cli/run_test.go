package cli_test

import (
	"context"
	"fmt"
	"io"
	iofs "io/fs"
	"net/http"
	"os"
	"strings"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest"
	"go.uber.org/zap/zaptest/observer"

	"github.com/rwx-research/captain-cli/internal/backend"
	"github.com/rwx-research/captain-cli/internal/backend/local"
	"github.com/rwx-research/captain-cli/internal/backend/remote"
	"github.com/rwx-research/captain-cli/internal/cli"
	"github.com/rwx-research/captain-cli/internal/errors"
	"github.com/rwx-research/captain-cli/internal/exec"
	"github.com/rwx-research/captain-cli/internal/fs"
	"github.com/rwx-research/captain-cli/internal/mocks"
	"github.com/rwx-research/captain-cli/internal/parsing"
	"github.com/rwx-research/captain-cli/internal/targetedretries"
	"github.com/rwx-research/captain-cli/internal/testing"
	v1 "github.com/rwx-research/captain-cli/internal/testingschema/v1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Run", func() {
	var (
		arg                 string
		testResultsFilePath string
		err                 error
		ctx                 context.Context
		mockCommand         *mocks.Command
		service             cli.Service
		core                zapcore.Core
		recordedLogs        *observer.ObservedLogs
		filesOpened         []string
		runConfig           cli.RunConfig

		testResultsFileUploaded, commandStarted, commandFinished, fetchedRunConfiguration bool
	)

	BeforeEach(func() {
		ctx = context.Background()
		err = nil
		testResultsFileUploaded = false
		commandStarted = false
		commandFinished = false
		fetchedRunConfiguration = false
		filesOpened = make([]string, 0)

		core, recordedLogs = observer.New(zapcore.InfoLevel)
		log := zaptest.NewLogger(GinkgoT(), zaptest.WrapOptions(
			zap.WrapCore(func(_ zapcore.Core) zapcore.Core { return core }),
		)).Sugar()
		service = cli.Service{
			API:        new(mocks.API),
			Log:        log,
			FileSystem: new(mocks.FileSystem),
			TaskRunner: new(mocks.TaskRunner),
			ParseConfig: parsing.Config{
				MutuallyExclusiveParsers: []parsing.Parser{new(mocks.Parser)},
				Logger:                   log,
			},
		}

		// Set up default mock for GetQuarantinedTests that returns empty slice
		mockGetQuarantinedTests := func(
			_ context.Context,
			_ string,
		) ([]backend.Test, error) {
			return []backend.Test{}, nil
		}
		service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests

		mockCommand = new(mocks.Command)
		mockCommand.MockStart = func() error {
			commandStarted = true
			return nil
		}

		newCommand := func(_ context.Context, cfg exec.CommandConfig) (exec.Command, error) {
			switch cfg.Name {
			case "retry":
				mockBundle := new(mocks.Command)
				mockBundle.MockStart = func() error {
					return nil
				}
				return mockBundle, nil
			default:
				Expect(cfg.Args).To(HaveLen(0))
				Expect(cfg.Name).To(Equal(arg))
				Expect(cfg.Env).To(HaveLen(0))
				return mockCommand, nil
			}
		}
		service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = newCommand

		service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
			*v1.TestResults,
			error,
		) {
			return &v1.TestResults{}, nil
		}

		// Caution: This needs to be an existing file. We don't actually read from it, however the glob expansion
		// functionality is not mocked, i.e. it still uses the file-system.
		testResultsFilePath = "run.go"

		mockGlob := func(_ string) ([]string, error) {
			return []string{testResultsFilePath}, nil
		}
		mockOpen := func(name string) (fs.File, error) {
			Expect(name).To(Equal(testResultsFilePath))
			filesOpened = append(filesOpened, name)

			file := new(mocks.File)
			file.Reader = strings.NewReader("")
			return file, nil
		}
		mockGetwd := func() (string, error) {
			return "/go/github.com/rwx-research/captain-cli", nil
		}
		mockMkdirTemp := func(_, _ string) (string, error) {
			return "/tmp/captain-test", nil
		}
		mockMkdirAll := func(_ string, _ os.FileMode) error {
			return nil
		}
		mockCreate := func(_ string) (fs.File, error) {
			return &mocks.File{
				Builder: new(strings.Builder),
				Reader:  strings.NewReader(""),
			}, nil
		}
		mockRemove := func(string) error {
			return nil
		}

		service.FileSystem.(*mocks.FileSystem).MockOpen = mockOpen
		service.FileSystem.(*mocks.FileSystem).MockGlob = mockGlob
		service.FileSystem.(*mocks.FileSystem).MockGetwd = mockGetwd
		service.FileSystem.(*mocks.FileSystem).MockMkdirTemp = mockMkdirTemp
		service.FileSystem.(*mocks.FileSystem).MockMkdirAll = mockMkdirAll
		service.FileSystem.(*mocks.FileSystem).MockCreate = mockCreate
		service.FileSystem.(*mocks.FileSystem).MockRemove = mockRemove

		arg = fmt.Sprintf("fake-command-%d", GinkgoRandomSeed())
		runConfig = cli.RunConfig{
			Command:             arg,
			TestResultsFileGlob: testResultsFilePath,
			SuiteID:             "test",
		}
	})

	JustBeforeEach(func() {
		err = service.RunSuite(ctx, runConfig)
	})

	Context("with an invalid run config", func() {
		BeforeEach(func() {
			runConfig = cli.RunConfig{
				Args:                 []string{arg},
				TestResultsFileGlob:  testResultsFilePath,
				SuiteID:              "test",
				Retries:              1,
				RetryCommandTemplate: "",
			}
		})

		It("errs", func() {
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring("Missing retry command"))
		})
	})

	Context("under expected conditions", func() {
		BeforeEach(func() {
			mockUploadTestResults := func(
				_ context.Context,
				_ string,
				_ v1.TestResults,
			) ([]backend.TestResultsUploadResult, error) {
				testResultsFileUploaded = true
				return []backend.TestResultsUploadResult{{OriginalPaths: []string{testResultsFilePath}, Uploaded: true}}, nil
			}
			service.API.(*mocks.API).MockUpdateTestResults = mockUploadTestResults

			mockGetRunConfiguration := func(
				_ context.Context,
				_ string,
			) (backend.RunConfiguration, error) {
				fetchedRunConfiguration = true
				return backend.RunConfiguration{}, nil
			}
			service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

			mockCommand.MockWait = func() error {
				commandFinished = true
				return nil
			}
		})

		Context("when the parser provides independent timings", func() {
			BeforeEach(func() {
				manifest := v1.TimingManifest{FileTimings: []testing.TestFileTiming{
					{Filepath: "example/pkg", Duration: 123},
				}}
				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(
					io.Reader,
				) (*v1.TestResults, error) {
					return &v1.TestResults{TimingManifests: []v1.TimingManifest{manifest}}, nil
				}
				service.API.(*mocks.API).MockUpdateTestResults = func(
					_ context.Context, _ string, results v1.TestResults,
				) ([]backend.TestResultsUploadResult, error) {
					Expect(results.TimingManifests).To(Equal([]v1.TimingManifest{manifest}))
					testResultsFileUploaded = true
					return nil, nil
				}
			})
			It("retains manifests through the run and report flow even without individual tests", func() {
				Expect(err).NotTo(HaveOccurred())
				Expect(testResultsFileUploaded).To(BeTrue())
			})
		})

		It("doesn't return an error", func() {
			Expect(err).ToNot(HaveOccurred())
		})

		It("runs the supplied command", func() {
			Expect(commandStarted).To(BeTrue())
		})

		It("waits until the supplied command stopped running", func() {
			Expect(commandFinished).To(BeTrue())
		})

		It("fetches the run configuration with the quarantined tests", func() {
			Expect(fetchedRunConfiguration).To(BeTrue())
		})

		It("reads the test results file", func() {
			Expect(filesOpened).To(ContainElement(testResultsFilePath))
		})

		It("uploads the test results file", func() {
			Expect(testResultsFileUploaded).To(BeTrue())
		})

		It("logs the uploaded files", func() {
			logMessages := make([]string, 0)

			for _, log := range recordedLogs.All() {
				logMessages = append(logMessages, log.Message)
			}

			Expect(logMessages).To(ContainElement(ContainSubstring("Found 1 test result file")))
			Expect(logMessages).To(ContainElement(ContainSubstring(
				fmt.Sprintf("- Updated Captain with results from %v", testResultsFilePath),
			)))
		})

		Context("With updating disabled and a local client", func() {
			BeforeEach(func() {
				runConfig = cli.RunConfig{
					Command:             arg,
					TestResultsFileGlob: testResultsFilePath,
					SuiteID:             "test",
					UpdateStoredResults: false,
				}
				service.API = local.Client{}
			})

			It("runs the supplied command", func() {
				Expect(commandStarted).To(BeTrue())
			})

			It("waits until the supplied command stopped running", func() {
				Expect(commandFinished).To(BeTrue())
			})

			It("reads the test results file", func() {
				Expect(filesOpened).To(ContainElement(testResultsFilePath))
			})

			It("does not upload the test results file", func() {
				Expect(testResultsFileUploaded).To(BeFalse())
			})

			It("does not log the uploaded files", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).NotTo(ContainElement(ContainSubstring("Found 1 test result file")))
				Expect(logMessages).NotTo(ContainElement(ContainSubstring(
					fmt.Sprintf("- Updated Captain with results from %v", testResultsFilePath),
				)))
			})
		})

		Context("With uploading disabled and a remote client", func() {
			var mockRoundTripper func(*http.Request) (*http.Response, error)

			BeforeEach(func() {
				runConfig = cli.RunConfig{
					Command:             arg,
					TestResultsFileGlob: testResultsFilePath,
					SuiteID:             "test",
					UploadResults:       false,
				}
				mockRoundTripper = func(req *http.Request) (*http.Response, error) {
					var resp http.Response

					Expect(req.Method).To(Equal(http.MethodGet))

					if strings.HasSuffix(req.URL.Path, "quarantined_tests") {
						resp.Body = io.NopCloser(strings.NewReader(`[]`))
					} else {
						Expect(req.URL.Path).To(HaveSuffix("run_configuration"))
						resp.Body = io.NopCloser(strings.NewReader(`{}`))
					}

					return &resp, nil
				}
				service.API = remote.Client{RoundTrip: mockRoundTripper}
			})

			It("runs the supplied command", func() {
				Expect(commandStarted).To(BeTrue())
			})

			It("waits until the supplied command stopped running", func() {
				Expect(commandFinished).To(BeTrue())
			})

			It("reads the test results file", func() {
				Expect(filesOpened).To(ContainElement(testResultsFilePath))
			})

			It("does not upload the test results file", func() {
				Expect(testResultsFileUploaded).To(BeFalse())
			})

			It("does not log the uploaded files", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).NotTo(ContainElement(ContainSubstring("Found 1 test result file")))
				Expect(logMessages).NotTo(ContainElement(ContainSubstring(
					fmt.Sprintf("- Updated Captain with results from %v", testResultsFilePath),
				)))
			})
		})

		Context("RWX OTEL span attributes", func() {
			var (
				otelSpanPath string
				createdFiles map[string]*strings.Builder
				existingFile map[string]bool
			)

			BeforeEach(func() {
				otelSpanPath = "/tmp/rwx-otel-span"
				Expect(os.Setenv("RWX_OTEL_SPAN", otelSpanPath)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv("RWX_OTEL_SPAN")).To(Succeed())
				})

				firstTestDescription := fmt.Sprintf("first-successful-description-%d", GinkgoRandomSeed()+1)
				secondTestDescription := fmt.Sprintf("second-failed-description-%d", GinkgoRandomSeed()+2)
				thirdTestDescription := fmt.Sprintf("third-timeout-description-%d", GinkgoRandomSeed()+3)

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					return &v1.TestResults{
						Tests: []v1.Test{
							{
								Name:     firstTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: v1.NewSuccessfulTestStatus(),
								},
							},
							{
								Name:     secondTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: v1.NewFailedTestStatus(nil, nil, nil),
								},
							},
							{
								Name:     thirdTestDescription,
								Location: &v1.Location{File: "/other/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: v1.NewTimedOutTestStatus(nil, nil, nil),
								},
							},
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetQuarantinedTests = func(
					_ context.Context,
					_ string,
				) ([]backend.Test, error) {
					return []backend.Test{
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", thirdTestDescription, "/other/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					}, nil
				}

				createdFiles = make(map[string]*strings.Builder)
				existingFile = make(map[string]bool)

				service.FileSystem.(*mocks.FileSystem).MockStat = func(name string) (os.FileInfo, error) {
					if existingFile[name] {
						return mocks.FileInfo{}, nil
					}

					return nil, os.ErrNotExist
				}
				service.FileSystem.(*mocks.FileSystem).MockCreate = func(path string) (fs.File, error) {
					builder := new(strings.Builder)
					createdFiles[path] = builder

					return &mocks.File{
						Builder: builder,
						Reader:  strings.NewReader(""),
					}, nil
				}
			})

			It("writes final span attributes in RWX OTEL span path", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.suite-id.json", otelSpanPath)].String()).To(Equal(`"test"`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.status.json", otelSpanPath)].String()).To(Equal(`"failed"`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.tests.json", otelSpanPath)].String()).To(Equal(`3`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.flaky.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.other-errors.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.retries.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.canceled.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.failed.json", otelSpanPath)].String()).To(Equal(`1`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.pended.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.quarantined.json", otelSpanPath)].String()).To(Equal(`1`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.skipped.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.successful.json", otelSpanPath)].String()).To(Equal(`1`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.timed-out.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.summary.todo.json", otelSpanPath)].String()).To(Equal(`0`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.failures.quarantined.json", otelSpanPath)].String()).To(Equal(`1`))
				Expect(createdFiles[fmt.Sprintf("%s/rwx.tests.failures.actionable.json", otelSpanPath)].String()).To(Equal(`1`))
			})

			Context("when an attribute file already exists", func() {
				BeforeEach(func() {
					existingFile[fmt.Sprintf("%s/rwx.tests.suite-id.json", otelSpanPath)] = true
				})

				It("warns and skips writing all attributes", func() {
					Expect(err).NotTo(HaveOccurred())
					Expect(createdFiles).NotTo(HaveKey(fmt.Sprintf("%s/rwx.tests.summary.tests.json", otelSpanPath)))
					Expect(createdFiles).NotTo(HaveKey(fmt.Sprintf("%s/rwx.tests.summary.flaky.json", otelSpanPath)))

					logMessages := make([]string, 0)
					for _, log := range recordedLogs.All() {
						logMessages = append(logMessages, log.Message)
					}

					Expect(logMessages).To(ContainElement(
						ContainSubstring("Skipping RWX OTEL span attributes because they were already written"),
					))
				})
			})

			Context("when writing attributes fails", func() {
				BeforeEach(func() {
					service.FileSystem.(*mocks.FileSystem).MockCreate = func(path string) (fs.File, error) {
						if strings.HasPrefix(path, otelSpanPath+"/") {
							return nil, iofs.ErrPermission
						}

						builder := new(strings.Builder)
						createdFiles[path] = builder

						return &mocks.File{
							Builder: builder,
							Reader:  strings.NewReader(""),
						}, nil
					}
				})

				It("warns but does not fail the run", func() {
					Expect(err).NotTo(HaveOccurred())

					logMessages := make([]string, 0)
					for _, log := range recordedLogs.All() {
						logMessages = append(logMessages, log.Message)
					}

					Expect(logMessages).To(ContainElement(ContainSubstring("Unable to write RWX OTEL span attributes")))
				})
			})
		})
	})

	Context("with an erroring command", func() {
		var (
			exitCode                       int
			firstFailedTestDescription     string
			secondFailedTestDescription    string
			firstSuccessfulTestDescription string
			uploadedTestResults            *v1.TestResults
		)

		BeforeEach(func() {
			uploadedTestResults = nil
			exitCode = int(GinkgoRandomSeed() + 1)
			firstFailedTestDescription = fmt.Sprintf("first-failed-description-%d", GinkgoRandomSeed()+2)
			secondFailedTestDescription = fmt.Sprintf("second-failed-description-%d", GinkgoRandomSeed()+3)
			firstSuccessfulTestDescription = fmt.Sprintf("first-successful-description-%d", GinkgoRandomSeed()+4)

			mockGetExitStatusFromError := func(error) (int, error) {
				return exitCode, nil
			}
			service.TaskRunner.(*mocks.TaskRunner).MockGetExitStatusFromError = mockGetExitStatusFromError

			service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
				*v1.TestResults,
				error,
			) {
				return &v1.TestResults{
					Tests: []v1.Test{
						{
							Name:     firstSuccessfulTestDescription,
							Location: &v1.Location{File: "/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: v1.NewSuccessfulTestStatus(),
							},
						},
						{
							Name:     firstFailedTestDescription,
							Location: &v1.Location{File: "/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: v1.NewFailedTestStatus(nil, nil, nil),
							},
						},
						{
							Name:     secondFailedTestDescription,
							Location: &v1.Location{File: "/other/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: v1.NewTimedOutTestStatus(nil, nil, nil),
							},
						},
					},
				}, nil
			}

			mockUploadTestResults := func(
				_ context.Context,
				_ string,
				testResults v1.TestResults,
			) ([]backend.TestResultsUploadResult, error) {
				testResultsFileUploaded = true

				uploadedTestResults = &testResults

				return []backend.TestResultsUploadResult{
					{OriginalPaths: []string{testResultsFilePath}, Uploaded: true},
					{OriginalPaths: []string{"./fake/path/1.json", "./fake/path/2.json"}, Uploaded: false},
				}, nil
			}
			service.API.(*mocks.API).MockUpdateTestResults = mockUploadTestResults
		})

		Context("no quarantined tests", func() {
			It("returns the error code of the command", func() {
				Expect(err).To(HaveOccurred())
				executionError, ok := errors.AsExecutionError(err)
				Expect(ok).To(BeTrue(), "Error is an execution error")
				Expect(executionError.Code).To(Equal(exitCode))
			})

			It("logs details about the file uploads", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).To(ContainElement(ContainSubstring("Found 3 test result files:")))
				Expect(logMessages).To(ContainElement(fmt.Sprintf("- Updated Captain with results from %v", testResultsFilePath)))
				Expect(logMessages).To(ContainElement("- Unable to update Captain with results from ./fake/path/1.json"))
				Expect(logMessages).To(ContainElement("- Unable to update Captain with results from ./fake/path/2.json"))
			})
		})

		Context("on RWX without a retry command", func() {
			var (
				tipsPath     string
				createdFiles map[string]*strings.Builder
			)

			BeforeEach(func() {
				tipsPath = "/tmp/rwx-tips"
				Expect(os.Setenv("RWX_TIPS", tipsPath)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv("RWX_TIPS")).To(Succeed())
				})

				createdFiles = make(map[string]*strings.Builder)
				service.FileSystem.(*mocks.FileSystem).MockCreate = func(path string) (fs.File, error) {
					builder := new(strings.Builder)
					createdFiles[path] = builder

					return &mocks.File{
						Builder: builder,
						Reader:  strings.NewReader(""),
					}, nil
				}

				runConfig.WriteRetryFailedTestsAction = true
			})

			It("writes the configure retry command tip", func() {
				tipFile := fmt.Sprintf("%s/configure-captain-retry-command", tipsPath)
				Expect(createdFiles).To(HaveKey(tipFile))
				Expect(createdFiles[tipFile].String()).To(Equal(
					"Configure Captain retry command to enable RWX to retry only failed tests.",
				))
			})

			Context("when retries are disabled", func() {
				BeforeEach(func() {
					runConfig.RetriesDisabled = true
				})

				It("does not write the configure retry command tip", func() {
					Expect(createdFiles).NotTo(HaveKey(fmt.Sprintf("%s/configure-captain-retry-command", tipsPath)))
				})

				It("still returns the error code of the command", func() {
					executionError, ok := errors.AsExecutionError(err)
					Expect(ok).To(BeTrue(), "Error is an execution error")
					Expect(executionError.Code).To(Equal(exitCode))
				})
			})
		})

		Context("other unknown tests quarantined", func() {
			BeforeEach(func() {
				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						QuarantinedTests: []backend.QuarantinedTest{
							{
								Test: backend.Test{
									CompositeIdentifier: fmt.Sprintf("%v -captain- %v", secondFailedTestDescription, "not/the/right/path.test"),
									IdentityComponents:  []string{"description", "file"},
									StrictIdentity:      true,
								},
							},
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration
			})

			It("returns the error code of the command", func() {
				Expect(err).To(HaveOccurred())
				executionError, ok := errors.AsExecutionError(err)
				Expect(ok).To(BeTrue(), "Error is an execution error")
				Expect(executionError.Code).To(Equal(exitCode))
			})
		})

		Context("other unknown tests quarantined", func() {
			BeforeEach(func() {
				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						QuarantinedTests: []backend.QuarantinedTest{
							{
								Test: backend.Test{
									CompositeIdentifier: "some-description -captain- huh",
									IdentityComponents:  []string{"description", "huh"},
									StrictIdentity:      true,
								},
							},
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration
			})

			It("returns the error code of the command", func() {
				Expect(err).To(HaveOccurred())
				executionError, ok := errors.AsExecutionError(err)
				Expect(ok).To(BeTrue(), "Error is an execution error")
				Expect(executionError.Code).To(Equal(exitCode))
			})

			It("does not log any quarantined tests", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).NotTo(ContainElement(ContainSubstring("under quarantine")))
				Expect(logMessages).NotTo(ContainElement(ContainSubstring("remaining actionable")))
				Expect(logMessages).NotTo(ContainElement(fmt.Sprintf("- %v", firstFailedTestDescription)))
				Expect(logMessages).NotTo(ContainElement(fmt.Sprintf("- %v", secondFailedTestDescription)))
			})
		})

		Context("some tests quarantined", func() {
			BeforeEach(func() {
				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						QuarantinedTests: []backend.QuarantinedTest{
							{
								Test: backend.Test{
									CompositeIdentifier: fmt.Sprintf("%v -captain- %v", secondFailedTestDescription, "/other/path/to/file.test"),
									IdentityComponents:  []string{"description", "file"},
									StrictIdentity:      true,
								},
							},
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				// Also set up GetQuarantinedTests to return the same quarantined tests
				mockGetQuarantinedTests := func(
					_ context.Context,
					_ string,
				) ([]backend.Test, error) {
					return []backend.Test{
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", secondFailedTestDescription, "/other/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests
			})

			It("returns the error code of the command", func() {
				Expect(err).To(HaveOccurred())
				executionError, ok := errors.AsExecutionError(err)
				Expect(ok).To(BeTrue(), "Error is an execution error")
				Expect(executionError.Code).To(Equal(exitCode))
			})

			It("logs the quarantined tests", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).To(ContainElement(ContainSubstring("1 of 2 failures under quarantine")))
				Expect(logMessages).To(ContainElement(ContainSubstring("1 remaining actionable failure")))
				Expect(logMessages).To(ContainElement(fmt.Sprintf("- %v", firstFailedTestDescription)))
				Expect(logMessages).To(ContainElement(fmt.Sprintf("- %v", secondFailedTestDescription)))
			})
		})

		Context("all tests quarantined tests fail", func() {
			BeforeEach(func() {
				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						QuarantinedTests: []backend.QuarantinedTest{
							{
								Test: backend.Test{
									CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstFailedTestDescription, "/path/to/file.test"),
									IdentityComponents:  []string{"description", "file"},
									StrictIdentity:      true,
								},
							},
							{
								Test: backend.Test{
									CompositeIdentifier: fmt.Sprintf("%v -captain- %v", secondFailedTestDescription, "/other/path/to/file.test"),
									IdentityComponents:  []string{"description", "file"},
									StrictIdentity:      true,
								},
							},
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				// Also set up GetQuarantinedTests to return the same quarantined tests
				mockGetQuarantinedTests := func(
					_ context.Context,
					_ string,
				) ([]backend.Test, error) {
					return []backend.Test{
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstFailedTestDescription, "/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", secondFailedTestDescription, "/other/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests
			})

			It("doesn't return an error", func() {
				Expect(err).ToNot(HaveOccurred())
			})

			It("logs the quarantined tests", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).To(ContainElement(ContainSubstring("2 of 2 failures under quarantine")))
				Expect(logMessages).NotTo(ContainElement(ContainSubstring("remaining actionable")))
				Expect(logMessages).To(ContainElement(fmt.Sprintf("- %v", firstFailedTestDescription)))
				Expect(logMessages).To(ContainElement(fmt.Sprintf("- %v", secondFailedTestDescription)))

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Quarantined).To(Equal(2))
				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))

				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusQuarantined))
				Expect(uploadedTestResults.Tests[1].Attempt.Status.OriginalStatus.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusQuarantined))
				Expect(uploadedTestResults.Tests[2].Attempt.Status.OriginalStatus.Kind).To(Equal(v1.TestStatusTimedOut))
			})
		})

		Context("some quarantined tests successful", func() {
			BeforeEach(func() {
				mockGetQuarantinedTests := func(
					_ context.Context,
					_ string,
				) ([]backend.Test, error) {
					return []backend.Test{
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstFailedTestDescription, "/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", secondFailedTestDescription, "/other/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstSuccessfulTestDescription, "/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests
			})

			It("doesn't return an error", func() {
				Expect(err).ToNot(HaveOccurred())
			})

			It("reports the original status of success", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).To(ContainElement(ContainSubstring("2 of 2 failures under quarantine")))
				Expect(logMessages).NotTo(ContainElement(ContainSubstring("remaining actionable")))
				Expect(logMessages).To(ContainElement(fmt.Sprintf("- %v", firstFailedTestDescription)))
				Expect(logMessages).To(ContainElement(fmt.Sprintf("- %v", secondFailedTestDescription)))

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))

				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusQuarantined))
				Expect(uploadedTestResults.Tests[1].Attempt.Status.OriginalStatus.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusQuarantined))
				Expect(uploadedTestResults.Tests[2].Attempt.Status.OriginalStatus.Kind).To(Equal(v1.TestStatusTimedOut))
			})
		})

		Context("test suite is quarantined", func() {
			BeforeEach(func() {
				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						IsSuiteQuarantined: true,
					}, nil
				}
				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration
			})

			It("doesn't return an error", func() {
				Expect(err).ToNot(HaveOccurred())
			})

			It("logs the failing tests", func() {
				logMessages := make([]string, 0)

				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).To(ContainElement(ContainSubstring("test suite exited with non-zero exit code")))
				Expect(logMessages).To(ContainElement(
					ContainSubstring("Exiting with exit code 0 because the test suite is quarantined"),
				))

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Quarantined).To(Equal(0))
				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusTimedOut))
			})
		})

		Context("test suite gets quarantined during execution", func() {
			var callCount int

			BeforeEach(func() {
				callCount = 0
				service.API.(*mocks.API).MockGetRunConfiguration = func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					callCount++
					if callCount == 1 {
						// Initial call - suite not quarantined
						return backend.RunConfiguration{
							IsSuiteQuarantined: false,
						}, nil
					}
					// Subsequent calls - suite quarantined
					return backend.RunConfiguration{
						IsSuiteQuarantined: true,
					}, nil
				}
			})

			It("returns nil when suite gets quarantined during execution", func() {
				Expect(err).ToNot(HaveOccurred())
			})

			It("logs the quarantine message when suite gets quarantined during execution", func() {
				logMessages := make([]string, 0)
				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).To(ContainElement(ContainSubstring(
					"Exiting with exit code 0 because the test suite is quarantined",
				)))
			})
		})

		Context("test suite quarantine check falls back when fresh fetch fails", func() {
			var callCount int

			BeforeEach(func() {
				callCount = 0
				service.API.(*mocks.API).MockGetRunConfiguration = func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					callCount++
					if callCount == 1 {
						// First call - suite quarantined
						return backend.RunConfiguration{
							IsSuiteQuarantined: true,
						}, nil
					}
					// Subsequent calls - fail
					return backend.RunConfiguration{}, errors.NewInternalError("API error")
				}
			})

			It("returns nil when fresh fetch fails but original config has suite quarantined", func() {
				Expect(err).ToNot(HaveOccurred())
			})

			It("logs fallback warning when fresh fetch fails", func() {
				logMessages := make([]string, 0)
				for _, log := range recordedLogs.All() {
					logMessages = append(logMessages, log.Message)
				}

				Expect(logMessages).To(ContainElement(ContainSubstring(
					"Failed to get the updated run configuration, will fall back to the original",
				)))
				Expect(logMessages).To(ContainElement(ContainSubstring(
					"Exiting with exit code 0 because the test suite is quarantined",
				)))
			})
		})
	})

	Context("with other errors", func() {
		var (
			exitCode                       int
			firstFailedTestDescription     string
			secondFailedTestDescription    string
			firstSuccessfulTestDescription string
		)

		BeforeEach(func() {
			exitCode = int(GinkgoRandomSeed() + 1)
			firstFailedTestDescription = fmt.Sprintf("first-failed-description-%d", GinkgoRandomSeed()+2)
			secondFailedTestDescription = fmt.Sprintf("second-failed-description-%d", GinkgoRandomSeed()+3)
			firstSuccessfulTestDescription = fmt.Sprintf("first-successful-description-%d", GinkgoRandomSeed()+4)

			mockGetExitStatusFromError := func(error) (int, error) {
				return exitCode, nil
			}
			service.TaskRunner.(*mocks.TaskRunner).MockGetExitStatusFromError = mockGetExitStatusFromError

			service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
				*v1.TestResults,
				error,
			) {
				return &v1.TestResults{
					OtherErrors: []v1.OtherError{
						{
							Message: "Something went wrong",
						},
					},
					Tests: []v1.Test{
						{
							Name:     firstSuccessfulTestDescription,
							Location: &v1.Location{File: "/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: v1.NewSuccessfulTestStatus(),
							},
						},
						{
							Name:     firstFailedTestDescription,
							Location: &v1.Location{File: "/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: v1.NewFailedTestStatus(nil, nil, nil),
							},
						},
						{
							Name:     secondFailedTestDescription,
							Location: &v1.Location{File: "/other/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: v1.NewTimedOutTestStatus(nil, nil, nil),
							},
						},
					},
				}, nil
			}

			mockUploadTestResults := func(
				_ context.Context,
				_ string,
				_ v1.TestResults,
			) ([]backend.TestResultsUploadResult, error) {
				testResultsFileUploaded = true

				return []backend.TestResultsUploadResult{
					{OriginalPaths: []string{testResultsFilePath}, Uploaded: true},
					{OriginalPaths: []string{"./fake/path/1.json", "./fake/path/2.json"}, Uploaded: false},
				}, nil
			}
			service.API.(*mocks.API).MockUpdateTestResults = mockUploadTestResults

			mockGetQuarantinedTests := func(
				_ context.Context,
				_ string,
			) ([]backend.Test, error) {
				return []backend.Test{
					{
						CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstFailedTestDescription, "/path/to/file.test"),
						IdentityComponents:  []string{"description", "file"},
						StrictIdentity:      true,
					},
					{
						CompositeIdentifier: fmt.Sprintf("%v -captain- %v", secondFailedTestDescription, "/other/path/to/file.test"),
						IdentityComponents:  []string{"description", "file"},
						StrictIdentity:      true,
					},
				}, nil
			}
			service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests
		})

		It("returns the error code of the command", func() {
			Expect(err).To(HaveOccurred())
			executionError, ok := errors.AsExecutionError(err)
			Expect(ok).To(BeTrue(), "Error is an execution error")
			Expect(executionError.Code).To(Equal(exitCode))
		})

		It("logs the quarantined tests", func() {
			logMessages := make([]string, 0)

			for _, log := range recordedLogs.All() {
				logMessages = append(logMessages, log.Message)
			}

			Expect(logMessages).To(ContainElement(ContainSubstring("2 of 2 failures under quarantine")))
		})

		It("logs the other error count", func() {
			logMessages := make([]string, 0)

			for _, log := range recordedLogs.All() {
				logMessages = append(logMessages, log.Message)
			}

			Expect(logMessages).To(ContainElement(ContainSubstring("1 other failure occurred")))
		})
	})

	Describe("retries", func() {
		var (
			parseCount            int
			exitCode              int
			uploadedTestResults   *v1.TestResults
			firstTestDescription  string
			secondTestDescription string
			thirdTestDescription  string
			firstInitialStatus    v1.TestStatus
			secondInitialStatus   v1.TestStatus
			thirdInitialStatus    v1.TestStatus
		)

		BeforeEach(func() {
			parseCount = 0
			exitCode = int(GinkgoRandomSeed() + 1)
			firstTestDescription = fmt.Sprintf("first-description-%d", GinkgoRandomSeed()+2)
			secondTestDescription = fmt.Sprintf("second-description-%d", GinkgoRandomSeed()+3)
			thirdTestDescription = fmt.Sprintf("third-description-%d", GinkgoRandomSeed()+4)
			firstInitialStatus = v1.NewFailedTestStatus(nil, nil, nil)
			secondInitialStatus = v1.NewFailedTestStatus(nil, nil, nil)
			thirdInitialStatus = v1.NewFailedTestStatus(nil, nil, nil)

			mockRename := func(_, _ string) error {
				return nil
			}
			service.FileSystem.(*mocks.FileSystem).MockRename = mockRename

			mockStat := func(string) (iofs.FileInfo, error) {
				return nil, iofs.ErrNotExist
			}
			service.FileSystem.(*mocks.FileSystem).MockStat = mockStat

			mockGetExitStatusFromError := func(error) (int, error) {
				return exitCode, nil
			}
			service.TaskRunner.(*mocks.TaskRunner).MockGetExitStatusFromError = mockGetExitStatusFromError

			mockUploadTestResults := func(
				_ context.Context,
				_ string,
				testResults v1.TestResults,
			) ([]backend.TestResultsUploadResult, error) {
				testResultsFileUploaded = true

				uploadedTestResults = &testResults

				return []backend.TestResultsUploadResult{
					{OriginalPaths: []string{testResultsFilePath}, Uploaded: true},
					{OriginalPaths: []string{"./fake/path/1.json", "./fake/path/2.json"}, Uploaded: false},
				}, nil
			}
			service.API.(*mocks.API).MockUpdateTestResults = mockUploadTestResults

			service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
				*v1.TestResults,
				error,
			) {
				parseCount++
				firstStatus := firstInitialStatus
				secondStatus := secondInitialStatus
				thirdStatus := thirdInitialStatus

				switch parseCount {
				case 2:
					secondStatus = v1.NewSuccessfulTestStatus()
					thirdStatus = v1.NewSuccessfulTestStatus()
				case 3:
					firstStatus = v1.NewSuccessfulTestStatus()
					secondStatus = v1.NewSuccessfulTestStatus()
					thirdStatus = v1.NewSuccessfulTestStatus()
				}

				return &v1.TestResults{
					Framework: v1.RubyRSpecFramework,
					Tests: []v1.Test{
						{
							ID:       &firstTestDescription,
							Name:     firstTestDescription,
							Location: &v1.Location{File: "/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: firstStatus,
							},
						},
						{
							ID:       &secondTestDescription,
							Name:     secondTestDescription,
							Location: &v1.Location{File: "/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: secondStatus,
							},
						},
						{
							ID:       &thirdTestDescription,
							Name:     thirdTestDescription,
							Location: &v1.Location{File: "/other/path/to/file.test"},
							Attempt: v1.TestAttempt{
								Status: thirdStatus,
							},
						},
					},
				}, nil
			}

			mockGetRunConfiguration := func(
				_ context.Context,
				_ string,
			) (backend.RunConfiguration, error) {
				fetchedRunConfiguration = true
				return backend.RunConfiguration{}, nil
			}
			service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

			runConfig = cli.RunConfig{
				Command:              arg,
				TestResultsFileGlob:  testResultsFilePath,
				SuiteID:              "test",
				Retries:              1,
				RetryCommandTemplate: "retry {{ tests }}",
				SubstitutionsByFramework: map[v1.Framework]targetedretries.Substitution{
					v1.RubyRSpecFramework: new(targetedretries.RubyRSpecSubstitution),
				},
			}
		})

		Context("when there are no remaining failures after some retries", func() {
			BeforeEach(func() {
				runConfig.Retries = 5
			})

			It("stops retrying", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(3))

				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[0].PastAttempts).To(HaveLen(2))
				Expect(uploadedTestResults.Tests[0].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[0].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[1].PastAttempts).To(HaveLen(2))
				Expect(uploadedTestResults.Tests[1].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[1].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusSuccessful))

				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[2].PastAttempts).To(HaveLen(2))
				Expect(uploadedTestResults.Tests[2].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[2].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusSuccessful))
			})
		})

		Context("when a failing test's location line and column are only known on the retry", func() {
			var timeoutTestDescription string

			BeforeEach(func() {
				timeoutTestDescription = fmt.Sprintf("timeout-description-%d", GinkgoRandomSeed()+5)
				line := 58
				column := 1

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					location := v1.Location{File: "flake.test.ts"}
					status := v1.NewFailedTestStatus(nil, nil, nil)
					if parseCount > 1 {
						location = v1.Location{File: "flake.test.ts", Line: &line, Column: &column}
						status = v1.NewSuccessfulTestStatus()
					}

					return &v1.TestResults{
						Framework: v1.JavaScriptJestFramework,
						Tests: []v1.Test{
							{
								Name:     timeoutTestDescription,
								Lineage:  []string{timeoutTestDescription},
								Location: &location,
								Attempt:  v1.TestAttempt{Status: status},
							},
						},
					}, nil
				}

				runConfig.Retries = 1
				//nolint:lll
				runConfig.RetryCommandTemplate = "retry --testPathPattern '{{ testPathPattern }}' --testNamePattern '{{ testNamePattern }}'"
				runConfig.SubstitutionsByFramework = map[v1.Framework]targetedretries.Substitution{
					v1.JavaScriptJestFramework: new(targetedretries.JavaScriptJestSubstitution),
				}
			})

			It("identifies the retried test as the original failure", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(1))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(1))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))

				Expect(uploadedTestResults.Tests).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[0].PastAttempts).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[0].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(recordedLogs.FilterMessageSnippet("appears to be misconfigured").Len()).To(BeZero())
			})
		})

		Context("when a retried result could belong to either of two tests with the same name", func() {
			var duplicateTestDescription string

			BeforeEach(func() {
				duplicateTestDescription = fmt.Sprintf("duplicate-description-%d", GinkgoRandomSeed()+7)
				firstLine := 10
				secondLine := 20
				column := 1

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					duplicateTest := func(line *int, column *int, status v1.TestStatus) v1.Test {
						return v1.Test{
							Name:     duplicateTestDescription,
							Lineage:  []string{duplicateTestDescription},
							Location: &v1.Location{File: "dupes.test.ts", Line: line, Column: column},
							Attempt:  v1.TestAttempt{Status: status},
						}
					}

					if parseCount == 1 {
						return &v1.TestResults{
							Framework: v1.JavaScriptJestFramework,
							Tests: []v1.Test{
								duplicateTest(&firstLine, &column, v1.NewFailedTestStatus(nil, nil, nil)),
								duplicateTest(&secondLine, &column, v1.NewFailedTestStatus(nil, nil, nil)),
							},
						}, nil
					}

					// The retry command does not pass --testLocationInResults, so neither retried result
					// says which of the two tests it is.
					return &v1.TestResults{
						Framework: v1.JavaScriptJestFramework,
						Tests: []v1.Test{
							duplicateTest(nil, nil, v1.NewSuccessfulTestStatus()),
							duplicateTest(nil, nil, v1.NewSuccessfulTestStatus()),
						},
					}, nil
				}

				runConfig.Retries = 1
				//nolint:lll
				runConfig.RetryCommandTemplate = "retry --testPathPattern '{{ testPathPattern }}' --testNamePattern '{{ testNamePattern }}'"
				runConfig.SubstitutionsByFramework = map[v1.Framework]targetedretries.Substitution{
					v1.JavaScriptJestFramework: new(targetedretries.JavaScriptJestSubstitution),
				}
			})

			It("warns about both originals it could not attach a result to", func() {
				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Failed).To(Equal(2))

				Expect(recordedLogs.FilterMessageSnippet("appears to be misconfigured").Len()).To(Equal(2))
			})
		})

		Context("when two original failures share an identity with the retried results", func() {
			var (
				sharedTestDescription string
				retriedStatuses       []v1.TestStatus
			)

			BeforeEach(func() {
				retriedStatuses = []v1.TestStatus{
					v1.NewSuccessfulTestStatus(),
					v1.NewFailedTestStatus(nil, nil, nil),
				}
				sharedTestDescription = fmt.Sprintf("shared-description-%d", GinkgoRandomSeed()+8)
				line := 7
				column := 21

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					// it.each reports the same name, line and column for every case it generates, so the
					// two tests are indistinguishable within an attempt as well as across attempts.
					sharedTest := func(status v1.TestStatus) v1.Test {
						return v1.Test{
							Name:     sharedTestDescription,
							Lineage:  []string{sharedTestDescription},
							Location: &v1.Location{File: "each.test.ts", Line: &line, Column: &column},
							Attempt:  v1.TestAttempt{Status: status},
						}
					}

					if parseCount == 1 {
						return &v1.TestResults{
							Framework: v1.JavaScriptJestFramework,
							Tests: []v1.Test{
								sharedTest(v1.NewFailedTestStatus(nil, nil, nil)),
								sharedTest(v1.NewFailedTestStatus(nil, nil, nil)),
							},
						}, nil
					}

					return &v1.TestResults{
						Framework: v1.JavaScriptJestFramework,
						Tests: []v1.Test{
							sharedTest(retriedStatuses[0]),
							sharedTest(retriedStatuses[1]),
						},
					}, nil
				}

				runConfig.Retries = 1
				//nolint:lll
				runConfig.RetryCommandTemplate = "retry --testPathPattern '{{ testPathPattern }}' --testNamePattern '{{ testNamePattern }}'"
				runConfig.SubstitutionsByFramework = map[v1.Framework]targetedretries.Substitution{
					v1.JavaScriptJestFramework: new(targetedretries.JavaScriptJestSubstitution),
				}
			})

			It("reports that the retried results share the original's identity", func() {
				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Failed).To(Equal(2))

				warnings := recordedLogs.FilterMessageSnippet("appears to be misconfigured")
				Expect(warnings.Len()).To(Equal(2))

				message := warnings.All()[0].Message
				Expect(message).To(ContainSubstring(
					"2 retried test(s) share this test's exact identity, so Captain could not tell which " +
						"result belongs to it.",
				))
				Expect(message).NotTo(ContainSubstring("Retried test differs by:"))
			})

			Context("and all of the retried results pass", func() {
				BeforeEach(func() {
					retriedStatuses = []v1.TestStatus{v1.NewSuccessfulTestStatus(), v1.NewSuccessfulTestStatus()}
				})

				It("recovers both originals", func() {
					Expect(err).NotTo(HaveOccurred())
					Expect(uploadedTestResults).ToNot(BeNil())
					Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
					Expect(uploadedTestResults.Summary.Flaky).To(Equal(2))

					Expect(recordedLogs.FilterMessageSnippet("appears to be misconfigured").Len()).To(Equal(0))
				})
			})
		})

		Context("when an xUnit theory row fails again and a row with the same name passes", func() {
			BeforeEach(func() {
				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					row := func(argument string, status v1.TestStatus) v1.Test {
						return v1.Test{
							Name: "Repro.Tests.Theory",
							Attempt: v1.TestAttempt{
								Meta:   map[string]any{"type": "Repro.Tests", "method": "Theory(x: " + argument + ")"},
								Status: status,
							},
						}
					}

					return &v1.TestResults{
						Framework: v1.DotNetxUnitFramework,
						Tests: []v1.Test{
							row("1", v1.NewFailedTestStatus(nil, nil, nil)),
							row("2", v1.NewSuccessfulTestStatus()),
						},
					}, nil
				}

				runConfig.Retries = 1
				runConfig.RetryCommandTemplate = "retry --filter '{{ filter }}'"
				runConfig.SubstitutionsByFramework = map[v1.Framework]targetedretries.Substitution{
					v1.DotNetxUnitFramework: new(targetedretries.DotNetxUnitSubstitution),
				}
			})

			It("keeps the failure and reports that the retried results share its identity", func() {
				Expect(parseCount).To(Equal(2))
				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Failed).To(Equal(1))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(1))

				warnings := recordedLogs.FilterMessageSnippet("share this test's exact identity")
				Expect(warnings.Len()).To(Equal(1))
			})
		})

		Context("when no test in the output of the retry command matches the original failure", func() {
			var originalTestDescription string

			BeforeEach(func() {
				originalTestDescription = fmt.Sprintf("original-description-%d", GinkgoRandomSeed()+6)
				originalLine := 10

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					if parseCount == 1 {
						return &v1.TestResults{
							Framework: v1.JavaScriptJestFramework,
							Tests: []v1.Test{
								{
									Name:     originalTestDescription,
									Lineage:  []string{originalTestDescription},
									Location: &v1.Location{File: "flake.test.ts", Line: &originalLine},
									Attempt:  v1.TestAttempt{Status: v1.NewFailedTestStatus(nil, nil, nil)},
								},
							},
						}, nil
					}

					mangledTests := make([]v1.Test, 0, 5)
					for i := 0; i < 5; i++ {
						line := 20 + i
						mangledName := fmt.Sprintf("mangled-description-%d", i)
						mangledTests = append(mangledTests, v1.Test{
							Name:     mangledName,
							Lineage:  []string{mangledName},
							Location: &v1.Location{File: "flake.test.ts", Line: &line},
							Attempt:  v1.TestAttempt{Status: v1.NewSuccessfulTestStatus()},
						})
					}

					return &v1.TestResults{Framework: v1.JavaScriptJestFramework, Tests: mangledTests}, nil
				}

				runConfig.Retries = 1
				//nolint:lll
				runConfig.RetryCommandTemplate = "retry --testPathPattern '{{ testPathPattern }}' --testNamePattern '{{ testNamePattern }}'"
				runConfig.SubstitutionsByFramework = map[v1.Framework]targetedretries.Substitution{
					v1.JavaScriptJestFramework: new(targetedretries.JavaScriptJestSubstitution),
				}
			})

			It("names the original test and the nearest few tests it saw instead", func() {
				warnings := recordedLogs.FilterMessageSnippet("appears to be misconfigured")
				Expect(warnings.Len()).To(Equal(1))

				message := warnings.All()[0].Message
				Expect(message).To(ContainSubstring(fmt.Sprintf(
					"Original test: scope= :: id=nil :: name=%s",
					originalTestDescription,
				)))

				Expect(strings.Count(message, "Retried test differs by:")).To(Equal(3))
				Expect(message).To(ContainSubstring(
					"(3 of 5 tests with the same file in the retry output, least different first)",
				))
				Expect(message).To(ContainSubstring(fmt.Sprintf(
					"Retried test differs by: name (%s -> mangled-description-0), locationLine (10 -> 20), "+
						"lineage (____%s -> ____mangled-description-0)",
					originalTestDescription,
					originalTestDescription,
				)))
			})
		})

		Context("when there are pre- or post- retry commands", func() {
			var (
				preRetryCommandFinished, postRetryCommandFinished bool
				preRetryCommandStarted, postRetryCommandStarted   bool
			)

			BeforeEach(func() {
				runConfig.Retries = 1
				preRetryCommandStarted, preRetryCommandFinished = false, false
				postRetryCommandStarted, postRetryCommandFinished = false, false

				mockPreRetryCommand := new(mocks.Command)
				mockPreRetryCommand.MockStart = func() error {
					Expect(commandFinished).To(BeTrue(), "the original command should run before the first retry")

					commandStarted = false
					commandFinished = false
					preRetryCommandStarted = true

					return nil
				}
				mockPreRetryCommand.MockWait = func() error {
					Expect(preRetryCommandStarted).To(BeTrue())
					preRetryCommandFinished = true
					return nil
				}

				mockCommand.MockWait = func() error {
					commandFinished = true
					return nil
				}

				mockPostRetryCommand := new(mocks.Command)
				mockPostRetryCommand.MockStart = func() error {
					Expect(commandFinished).To(BeTrue())
					Expect(preRetryCommandFinished).To(BeTrue())
					postRetryCommandStarted = true
					return nil
				}
				mockPostRetryCommand.MockWait = func() error {
					Expect(postRetryCommandStarted).To(BeTrue())
					postRetryCommandFinished = true
					return nil
				}

				newCommand := func(_ context.Context, cfg exec.CommandConfig) (exec.Command, error) {
					switch cfg.Name {
					case "pre":
						Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_ATTEMPT_NUMBER=")))
						Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_INVOCATION_NUMBER=")))
						Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_COMMAND_ID=")))
						return mockPreRetryCommand, nil
					case "post":
						Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_ATTEMPT_NUMBER=")))
						Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_INVOCATION_NUMBER=")))
						Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_COMMAND_ID=")))
						return mockPostRetryCommand, nil
					default:
						if strings.Contains(cfg.Name, "retry") {
							Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_ATTEMPT_NUMBER=")))
							Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_INVOCATION_NUMBER=")))
							Expect(cfg.Env).To(ContainElement(ContainSubstring("CAPTAIN_RETRY_COMMAND_ID=")))
						} else {
							Expect(cfg.Env).NotTo(ContainElement(ContainSubstring("CAPTAIN_RETRY_ATTEMPT_NUMBER=")))
							Expect(cfg.Env).NotTo(ContainElement(ContainSubstring("CAPTAIN_RETRY_INVOCATION_NUMBER=")))
							Expect(cfg.Env).NotTo(ContainElement(ContainSubstring("CAPTAIN_RETRY_COMMAND_ID=")))
						}
						return mockCommand, nil
					}
				}
				service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = newCommand

				runConfig.PreRetryCommands = []string{"pre"}
				runConfig.PostRetryCommands = []string{"post"}
			})

			It("executes the pre-retry command before the command and the post-retry command afterwards", func() {
				Expect(err).ToNot(HaveOccurred())
				Expect(preRetryCommandStarted).To(BeTrue())
				Expect(preRetryCommandFinished).To(BeTrue())
				Expect(commandStarted).To(BeTrue())
				Expect(commandFinished).To(BeTrue())
				Expect(postRetryCommandStarted).To(BeTrue())
				Expect(postRetryCommandFinished).To(BeTrue())
			})
		})

		Context("when a intermediate artifacts path is defined", func() {
			var (
				intermediateTestResults []string
				mkdirCalled             bool
			)

			BeforeEach(func() {
				runConfig.IntermediateArtifactsPath = fmt.Sprintf("intermediate-results-%d", GinkgoRandomSeed())
				runConfig.AdditionalArtifactPaths = []string{"coverage/**/*", "reports/**/*", "/tmp/external/**/*"}
				runConfig.Retries = 2

				mkdirCalled = false

				mockMkdirAll := func(dir string, _ os.FileMode) error {
					Expect(dir).To(ContainSubstring(runConfig.IntermediateArtifactsPath))
					mkdirCalled = true
					return nil
				}
				service.FileSystem.(*mocks.FileSystem).MockMkdirAll = mockMkdirAll

				mockRename := func(old, newName string) error {
					Expect(old).To(Equal(testResultsFilePath))
					Expect(newName).To(ContainSubstring(runConfig.IntermediateArtifactsPath))
					intermediateTestResults = append(intermediateTestResults, newName)
					return nil
				}
				service.FileSystem.(*mocks.FileSystem).MockRename = mockRename

				mockStat := func(name string) (iofs.FileInfo, error) {
					switch name {
					case runConfig.IntermediateArtifactsPath:
						return mocks.FileInfo{Dir: true}, nil
					default:
						return nil, iofs.ErrNotExist
					}
				}
				service.FileSystem.(*mocks.FileSystem).MockStat = mockStat

				intermediateTestResults = make([]string, 0)
			})

			It("moves artifacts to the configured directory", func() {
				Expect(err).ToNot(HaveOccurred())
				Expect(mkdirCalled).To(BeTrue())
				Expect(intermediateTestResults).To(ContainElement(
					fmt.Sprintf("%s/original-attempt/__captain_working_directory/%s",
						runConfig.IntermediateArtifactsPath, testResultsFilePath)),
				)
				Expect(intermediateTestResults).To(ContainElement(
					fmt.Sprintf("%s/retry-1/command-1/__captain_working_directory/%s",
						runConfig.IntermediateArtifactsPath, testResultsFilePath)),
				)
				Expect(intermediateTestResults).To(ContainElement(
					fmt.Sprintf("%s/retry-2/command-1/__captain_working_directory/%s",
						runConfig.IntermediateArtifactsPath, testResultsFilePath)),
				)
			})
		})

		Context("when there are failures left after all retries", func() {
			BeforeEach(func() {
				runConfig.Retries = 1
			})

			It("stops retrying", func() {
				Expect(err).To(HaveOccurred())
				executionError, ok := errors.AsExecutionError(err)
				Expect(ok).To(BeTrue(), "Error is an execution error")
				Expect(executionError.Code).To(Equal(exitCode))

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(2))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(1))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(3))

				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[0].PastAttempts).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[0].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[1].PastAttempts).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[1].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[2].PastAttempts).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[2].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
			})
		})

		Context("when RWX gives notice of a spot interruption", func() {
			var (
				noticeExists bool
				retriesRun   int
				retryErr     error
			)

			BeforeEach(func() {
				runConfig.Retries = 3
				uploadedTestResults = nil
				noticeExists = true
				retriesRun = 0
				retryErr = errors.NewInternalError("retry failed")

				noticeFile := "/opt/rwx/task-data/task/rwx-spot-interruption/notice"
				Expect(os.Setenv("RWX_SPOT_INTERRUPTION_FILE", noticeFile)).To(Succeed())
				DeferCleanup(func() {
					Expect(os.Unsetenv("RWX_SPOT_INTERRUPTION_FILE")).To(Succeed())
				})
				service.FileSystem.(*mocks.FileSystem).MockStat = func(name string) (iofs.FileInfo, error) {
					if name == noticeFile && noticeExists {
						return nil, nil
					}
					return nil, iofs.ErrNotExist
				}

				service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = func(
					_ context.Context,
					cfg exec.CommandConfig,
				) (exec.Command, error) {
					if cfg.Name != "retry" {
						return mockCommand, nil
					}
					retriesRun++
					retry := new(mocks.Command)
					retry.MockStart = func() error { return nil }
					retry.MockWait = func() error { return retryErr }
					return retry, nil
				}
			})

			Context("and the test suite exits with 86", func() {
				BeforeEach(func() {
					exitCode = 86
				})

				It("exits with 86 right away, without retrying or uploading results", func() {
					executionError, ok := errors.AsExecutionError(err)
					Expect(ok).To(BeTrue(), "Error is an execution error")
					Expect(executionError.Code).To(Equal(86))
					Expect(retriesRun).To(Equal(0))
					Expect(uploadedTestResults).To(BeNil())
				})

				Context("but RWX did not write the notice", func() {
					BeforeEach(func() {
						noticeExists = false
					})

					It("treats 86 as an ordinary failure", func() {
						Expect(retriesRun).To(BeNumerically(">", 0))
						Expect(uploadedTestResults).NotTo(BeNil())
					})
				})
			})

			Context("and a retry exits with 86", func() {
				BeforeEach(func() {
					exitCode = 1
					service.TaskRunner.(*mocks.TaskRunner).MockGetExitStatusFromError = func(err error) (int, error) {
						if errors.Is(err, retryErr) {
							return 86, nil
						}
						return exitCode, nil
					}
				})

				It("exits with 86 right away, without further retries or uploading results", func() {
					executionError, ok := errors.AsExecutionError(err)
					Expect(ok).To(BeTrue(), "Error is an execution error")
					Expect(executionError.Code).To(Equal(86))
					Expect(retriesRun).To(Equal(1))
					Expect(uploadedTestResults).To(BeNil())
				})
			})
		})

		Context("when quarantining is set up", func() {
			BeforeEach(func() {
				runConfig.Retries = 1

				mockGetQuarantinedTests := func(
					_ context.Context,
					_ string,
				) ([]backend.Test, error) {
					return []backend.Test{
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstTestDescription, "/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests
			})

			It("quarantines any remaining failures that are marked as such", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(2))
				Expect(uploadedTestResults.Summary.Quarantined).To(Equal(1))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(3))

				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusQuarantined))
				Expect(uploadedTestResults.Tests[0].Attempt.Status.OriginalStatus.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[0].PastAttempts).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[0].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[1].PastAttempts).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[1].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[2].PastAttempts).To(HaveLen(1))
				Expect(uploadedTestResults.Tests[2].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
			})
		})

		Context("when quarantined tests should not be retried", func() {
			BeforeEach(func() {
				runConfig.Retries = 2
				runConfig.QuarantinedTestRetries = 0

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						QuarantinedTests: []backend.QuarantinedTest{
							{
								Test: backend.Test{
									CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstTestDescription, "/path/to/file.test"),
									IdentityComponents:  []string{"description", "file"},
									StrictIdentity:      true,
								},
							},
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				mockGetQuarantinedTests := func(
					_ context.Context,
					_ string,
				) ([]backend.Test, error) {
					return []backend.Test{
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstTestDescription, "/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++
					secondStatus := secondInitialStatus
					thirdStatus := thirdInitialStatus

					if parseCount > 1 {
						if parseCount == 2 {
							secondStatus = v1.NewFailedTestStatus(nil, nil, nil)
							thirdStatus = v1.NewFailedTestStatus(nil, nil, nil)
						} else {
							secondStatus = v1.NewSuccessfulTestStatus()
							thirdStatus = v1.NewSuccessfulTestStatus()
						}

						return &v1.TestResults{
							Framework: v1.RubyRSpecFramework,
							Tests: []v1.Test{
								{
									ID:       &secondTestDescription,
									Name:     secondTestDescription,
									Location: &v1.Location{File: "/path/to/file.test"},
									Attempt: v1.TestAttempt{
										Status: secondStatus,
									},
								},
								{
									ID:       &thirdTestDescription,
									Name:     thirdTestDescription,
									Location: &v1.Location{File: "/other/path/to/file.test"},
									Attempt: v1.TestAttempt{
										Status: thirdStatus,
									},
								},
							},
						}, nil
					}

					firstStatus := firstInitialStatus
					return &v1.TestResults{
						Framework: v1.RubyRSpecFramework,
						Tests: []v1.Test{
							{
								ID:       &firstTestDescription,
								Name:     firstTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: firstStatus,
								},
							},
							{
								ID:       &secondTestDescription,
								Name:     secondTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: secondStatus,
								},
							},
							{
								ID:       &thirdTestDescription,
								Name:     thirdTestDescription,
								Location: &v1.Location{File: "/other/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: thirdStatus,
								},
							},
						},
					}, nil
				}
			})

			It("does not retry quarantined tests", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(2))
				Expect(uploadedTestResults.Summary.Quarantined).To(Equal(1))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(2))

				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusQuarantined))
				Expect(uploadedTestResults.Tests[0].Attempt.Status.OriginalStatus.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[0].PastAttempts).To(HaveLen(0), "Quarantined test should not be retried")

				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[1].PastAttempts).To(HaveLen(2), "Non-quarantined test should be retried twice")
				Expect(uploadedTestResults.Tests[1].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[1].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[2].PastAttempts).To(HaveLen(2), "Non-quarantined test should be retried twice")
				Expect(uploadedTestResults.Tests[2].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[2].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusFailed))
			})
		})

		Context("when quarantined tests should be retried (default behavior)", func() {
			BeforeEach(func() {
				runConfig.Retries = 2
				runConfig.QuarantinedTestRetries = -1

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						QuarantinedTests: []backend.QuarantinedTest{
							{
								Test: backend.Test{
									CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstTestDescription, "/path/to/file.test"),
									IdentityComponents:  []string{"description", "file"},
									StrictIdentity:      true,
								},
							},
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				mockGetQuarantinedTests := func(
					_ context.Context,
					_ string,
				) ([]backend.Test, error) {
					return []backend.Test{
						{
							CompositeIdentifier: fmt.Sprintf("%v -captain- %v", firstTestDescription, "/path/to/file.test"),
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					}, nil
				}
				service.API.(*mocks.API).MockGetQuarantinedTests = mockGetQuarantinedTests

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++
					firstStatus := firstInitialStatus
					secondStatus := secondInitialStatus
					thirdStatus := thirdInitialStatus

					if parseCount > 1 {
						if parseCount == 2 {
							firstStatus = v1.NewFailedTestStatus(nil, nil, nil)
							secondStatus = v1.NewFailedTestStatus(nil, nil, nil)
							thirdStatus = v1.NewFailedTestStatus(nil, nil, nil)
						} else {
							firstStatus = v1.NewSuccessfulTestStatus()
							secondStatus = v1.NewSuccessfulTestStatus()
							thirdStatus = v1.NewSuccessfulTestStatus()
						}
					}

					return &v1.TestResults{
						Framework: v1.RubyRSpecFramework,
						Tests: []v1.Test{
							{
								ID:       &firstTestDescription,
								Name:     firstTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: firstStatus,
								},
							},
							{
								ID:       &secondTestDescription,
								Name:     secondTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: secondStatus,
								},
							},
							{
								ID:       &thirdTestDescription,
								Name:     thirdTestDescription,
								Location: &v1.Location{File: "/other/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: thirdStatus,
								},
							},
						},
					}, nil
				}
			})

			It("retries quarantined tests when flag is false", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(3))
				Expect(uploadedTestResults.Summary.Quarantined).To(Equal(0))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(3))

				Expect(uploadedTestResults.Tests[0].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[0].PastAttempts).To(HaveLen(2),
					"Quarantined test should be retried when flag is false")
				Expect(uploadedTestResults.Tests[0].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[0].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[1].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[1].PastAttempts).To(HaveLen(2), "Non-quarantined test should be retried")
				Expect(uploadedTestResults.Tests[1].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[1].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusFailed))

				Expect(uploadedTestResults.Tests[2].Attempt.Status.Kind).To(Equal(v1.TestStatusSuccessful))
				Expect(uploadedTestResults.Tests[2].PastAttempts).To(HaveLen(2), "Non-quarantined test should be retried")
				Expect(uploadedTestResults.Tests[2].PastAttempts[0].Status.Kind).To(Equal(v1.TestStatusFailed))
				Expect(uploadedTestResults.Tests[2].PastAttempts[1].Status.Kind).To(Equal(v1.TestStatusFailed))
			})
		})

		Context("when retrying only flaky tests and there are no flaky tests", func() {
			BeforeEach(func() {
				runConfig.Retries = -1
				runConfig.FlakyRetries = 1

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{FlakyTests: []backend.Test{}}, nil
				}

				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration
			})

			It("does not retry", func() {
				Expect(err).To(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(3))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when retrying only flaky tests and only a subset of the failing tests are flaky", func() {
			BeforeEach(func() {
				runConfig.Retries = -1
				runConfig.FlakyRetries = 1

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						FlakyTests: []backend.Test{
							{
								CompositeIdentifier: firstTestDescription,
								IdentityComponents:  []string{"description"},
								StrictIdentity:      true,
							},
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				newCommand := func(_ context.Context, cfg exec.CommandConfig) (exec.Command, error) {
					if cfg.Name == "retry" {
						Expect(cfg.Args).To(ContainElement(ContainSubstring(firstTestDescription)))
						Expect(cfg.Args).NotTo(ContainElement(ContainSubstring(secondTestDescription)))
						Expect(cfg.Args).NotTo(ContainElement(ContainSubstring(thirdTestDescription)))
					}

					return mockCommand, nil
				}
				service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = newCommand
			})

			It("only retries the flaky ones", func() {
				// see assertions in newCommand
				Expect(err).To(HaveOccurred())
			})
		})

		Context("when retrying flaky more than the non-flaky tests", func() {
			var retryCount int

			BeforeEach(func() {
				runConfig.Retries = 1
				runConfig.FlakyRetries = 2
				retryCount = 0

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						FlakyTests: []backend.Test{
							{
								CompositeIdentifier: firstTestDescription,
								IdentityComponents:  []string{"description"},
								StrictIdentity:      true,
							},
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				newCommand := func(_ context.Context, cfg exec.CommandConfig) (exec.Command, error) {
					if cfg.Name == "retry" {
						retryCount++

						if retryCount == 1 {
							Expect(cfg.Args).To(ContainElement(ContainSubstring(firstTestDescription)))
							Expect(cfg.Args).To(ContainElement(ContainSubstring(secondTestDescription)))
							Expect(cfg.Args).To(ContainElement(ContainSubstring(thirdTestDescription)))
						} else {
							Expect(cfg.Args).To(ContainElement(ContainSubstring(firstTestDescription)))
							Expect(cfg.Args).NotTo(ContainElement(ContainSubstring(secondTestDescription)))
							Expect(cfg.Args).NotTo(ContainElement(ContainSubstring(thirdTestDescription)))
						}
					}

					return mockCommand, nil
				}
				service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = newCommand

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					firstStatus := firstInitialStatus
					secondStatus := secondInitialStatus
					thirdStatus := thirdInitialStatus

					return &v1.TestResults{
						Framework: v1.RubyRSpecFramework,
						Tests: []v1.Test{
							{
								ID:       &firstTestDescription,
								Name:     firstTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: firstStatus,
								},
							},
							{
								ID:       &secondTestDescription,
								Name:     secondTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: secondStatus,
								},
							},
							{
								ID:       &thirdTestDescription,
								Name:     thirdTestDescription,
								Location: &v1.Location{File: "/other/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: thirdStatus,
								},
							},
						},
					}, nil
				}
			})

			It("stops retrying the non-flaky ones after it exhausts the attempts", func() {
				// see assertions in newCommand
				Expect(err).To(HaveOccurred())
			})
		})

		Context("when retrying non-flaky more than the flaky tests", func() {
			var retryCount int

			BeforeEach(func() {
				runConfig.Retries = 2
				runConfig.FlakyRetries = 1
				retryCount = 0

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						FlakyTests: []backend.Test{
							{
								CompositeIdentifier: firstTestDescription,
								IdentityComponents:  []string{"description"},
								StrictIdentity:      true,
							},
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				newCommand := func(_ context.Context, cfg exec.CommandConfig) (exec.Command, error) {
					if cfg.Name == "retry" {
						retryCount++

						if retryCount == 1 {
							Expect(cfg.Args).To(ContainElement(ContainSubstring(firstTestDescription)))
							Expect(cfg.Args).To(ContainElement(ContainSubstring(secondTestDescription)))
							Expect(cfg.Args).To(ContainElement(ContainSubstring(thirdTestDescription)))
						} else {
							Expect(cfg.Args).NotTo(ContainElement(ContainSubstring(firstTestDescription)))
							Expect(cfg.Args).To(ContainElement(ContainSubstring(secondTestDescription)))
							Expect(cfg.Args).To(ContainElement(ContainSubstring(thirdTestDescription)))
						}
					}

					return mockCommand, nil
				}
				service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = newCommand

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					firstStatus := firstInitialStatus
					secondStatus := secondInitialStatus
					thirdStatus := thirdInitialStatus

					return &v1.TestResults{
						Framework: v1.RubyRSpecFramework,
						Tests: []v1.Test{
							{
								ID:       &firstTestDescription,
								Name:     firstTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: firstStatus,
								},
							},
							{
								ID:       &secondTestDescription,
								Name:     secondTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: secondStatus,
								},
							},
							{
								ID:       &thirdTestDescription,
								Name:     thirdTestDescription,
								Location: &v1.Location{File: "/other/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: thirdStatus,
								},
							},
						},
					}, nil
				}
			})

			It("stops retrying the flaky ones after it exhausts the attempts", func() {
				// see assertions in newCommand
				Expect(err).To(HaveOccurred())
			})
		})

		Context("when retrying everything and there are flaky tests", func() {
			BeforeEach(func() {
				runConfig.Retries = 2
				runConfig.FlakyRetries = -1

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						FlakyTests: []backend.Test{
							{
								CompositeIdentifier: firstTestDescription,
								IdentityComponents:  []string{"description"},
								StrictIdentity:      true,
							},
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration

				newCommand := func(_ context.Context, cfg exec.CommandConfig) (exec.Command, error) {
					if cfg.Name == "retry" {
						Expect(cfg.Args).To(ContainElement(ContainSubstring(firstTestDescription)))
						Expect(cfg.Args).To(ContainElement(ContainSubstring(secondTestDescription)))
						Expect(cfg.Args).To(ContainElement(ContainSubstring(thirdTestDescription)))
					}

					return mockCommand, nil
				}
				service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = newCommand

				service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
					*v1.TestResults,
					error,
				) {
					parseCount++

					firstStatus := firstInitialStatus
					secondStatus := secondInitialStatus
					thirdStatus := thirdInitialStatus

					return &v1.TestResults{
						Framework: v1.RubyRSpecFramework,
						Tests: []v1.Test{
							{
								ID:       &firstTestDescription,
								Name:     firstTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: firstStatus,
								},
							},
							{
								ID:       &secondTestDescription,
								Name:     secondTestDescription,
								Location: &v1.Location{File: "/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: secondStatus,
								},
							},
							{
								ID:       &thirdTestDescription,
								Name:     thirdTestDescription,
								Location: &v1.Location{File: "/other/path/to/file.test"},
								Attempt: v1.TestAttempt{
									Status: thirdStatus,
								},
							},
						},
					}, nil
				}
			})

			It("retries all tests until the attempts are exhausted, flaky or not", func() {
				// see assertions in newCommand
				Expect(err).To(HaveOccurred())
			})
		})

		Context("when failing fast and there are non-flaky failures that can't pass", func() {
			BeforeEach(func() {
				runConfig.Retries = -1
				runConfig.FlakyRetries = 1
				runConfig.FailRetriesFast = true

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						FlakyTests: []backend.Test{
							{
								CompositeIdentifier: firstTestDescription,
								IdentityComponents:  []string{"description"},
								StrictIdentity:      true,
							},
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration
			})

			It("fails quickly", func() {
				Expect(err).To(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(3))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when failing fast and there are non-flaky failures that pass fast enough", func() {
			BeforeEach(func() {
				runConfig.Retries = 1
				runConfig.FlakyRetries = 2
				runConfig.FailRetriesFast = true

				mockGetRunConfiguration := func(
					_ context.Context,
					_ string,
				) (backend.RunConfiguration, error) {
					return backend.RunConfiguration{
						FlakyTests: []backend.Test{
							{
								CompositeIdentifier: firstTestDescription,
								IdentityComponents:  []string{"description"},
								StrictIdentity:      true,
							},
						},
					}, nil
				}

				service.API.(*mocks.API).MockGetRunConfiguration = mockGetRunConfiguration
			})

			It("finishes retrying", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(3))
			})
		})

		Context("when there are too many failures by percent", func() {
			BeforeEach(func() {
				runConfig.MaxTestsToRetry = "50%"
				runConfig.Retries = 2
			})

			It("does not retry", func() {
				Expect(err).To(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(3))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when there are not too many failures by percent", func() {
			BeforeEach(func() {
				runConfig.MaxTestsToRetry = "200%"
				runConfig.Retries = 2
			})

			It("retries", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(3))
			})
		})

		Context("when there are too many failures by count", func() {
			BeforeEach(func() {
				runConfig.MaxTestsToRetry = "1"
				runConfig.Retries = 2
			})

			It("does not retry", func() {
				Expect(err).To(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(3))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when there are not too many failures by count", func() {
			BeforeEach(func() {
				runConfig.MaxTestsToRetry = "5"
				runConfig.Retries = 2
			})

			It("retries", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(3))
			})
		})

		Context("when using a custom command w/ JSON even though the framework is supported", func() {
			var removedFiles []string

			BeforeEach(func() {
				service.FileSystem.(*mocks.FileSystem).MockRemove = func(name string) error {
					removedFiles = append(removedFiles, name)
					return nil
				}

				service.FileSystem.(*mocks.FileSystem).MockCreateTemp = func(_ string, _ string) (fs.File, error) {
					mockFile := new(mocks.File)
					mockFile.Builder = new(strings.Builder)
					mockFile.MockName = func() string {
						return "json-temp-file"
					}
					return mockFile, nil
				}
				runConfig.Retries = 2
				runConfig.RetryCommandTemplate = "retry {{ jsonFilePath }}"

				newCommand := func(_ context.Context, cfg exec.CommandConfig) (exec.Command, error) {
					if cfg.Name == "retry" {
						Expect(cfg.Args).To(ContainElement(ContainSubstring("json-temp-file")))
					}

					return mockCommand, nil
				}
				service.TaskRunner.(*mocks.TaskRunner).MockNewCommand = newCommand
			})

			It("passes the JSON file to the retry command and cleans up", func() {
				// see assertions in newCommand
				Expect(err).NotTo(HaveOccurred())
				Expect(removedFiles).To(ContainElement("json-temp-file"))
			})
		})

		Context("when there are no failures", func() {
			BeforeEach(func() {
				firstInitialStatus = v1.NewSuccessfulTestStatus()
				secondInitialStatus = v1.NewSuccessfulTestStatus()
				thirdInitialStatus = v1.NewSuccessfulTestStatus()
				mockCommand.MockWait = func() error {
					commandFinished = true
					return nil
				}
			})

			It("does not retry", func() {
				Expect(err).NotTo(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(3))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(0))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when the template cannot compile", func() {
			BeforeEach(func() {
				runConfig.RetryCommandTemplate = "bundle exec rspec {{ tests }} {{ tests }}"
			})

			It("does not retry", func() {
				Expect(err).To(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(0))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(3))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when the framework does not have substitutions yet", func() {
			BeforeEach(func() {
				runConfig.SubstitutionsByFramework = map[v1.Framework]targetedretries.Substitution{}
			})

			It("does not retry", func() {
				Expect(err).To(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(0))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(3))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when the template is not valid for the framework", func() {
			BeforeEach(func() {
				runConfig.RetryCommandTemplate = "bundle exec rspec {{ wat }}"
			})

			It("does not retry", func() {
				Expect(err).To(HaveOccurred())

				Expect(uploadedTestResults).ToNot(BeNil())
				Expect(uploadedTestResults.Summary.Tests).To(Equal(3))
				Expect(uploadedTestResults.Summary.Successful).To(Equal(0))
				Expect(uploadedTestResults.Summary.Failed).To(Equal(3))
				Expect(uploadedTestResults.Summary.Retries).To(Equal(0))
			})
		})

		Context("when there are no results", func() {
			BeforeEach(func() {
				mockGlob := func(_ string) ([]string, error) {
					return []string{}, nil
				}
				service.FileSystem.(*mocks.FileSystem).MockGlob = mockGlob
			})

			It("does not retry", func() {
				Expect(err).To(HaveOccurred())
				executionError, ok := errors.AsExecutionError(err)
				Expect(ok).To(BeTrue(), "Error is an execution error")
				Expect(executionError.Code).To(Equal(exitCode))
			})
		})

		Context("when additional artifacts are configured", func() {
			var (
				intermediateTestResults     []string
				intermediateAdditionalFiles []string
				globManyCalled              bool
				additionalArtifactFiles     []string
			)

			BeforeEach(func() {
				runConfig.IntermediateArtifactsPath = fmt.Sprintf("intermediate-results-%d", GinkgoRandomSeed())
				runConfig.AdditionalArtifactPaths = []string{"coverage/**/*", "reports/**/*", "/tmp/external/**/*"}
				runConfig.Retries = 2

				intermediateTestResults = make([]string, 0)
				intermediateAdditionalFiles = make([]string, 0)
				globManyCalled = false

				additionalArtifactFiles = []string{
					"coverage/lcov.info",
					"coverage/coverage.json",
					"reports/junit.xml",
					"/tmp/external/performance.json",
				}

				mockMkdirAll := func(_ string, _ os.FileMode) error {
					return nil
				}
				service.FileSystem.(*mocks.FileSystem).MockMkdirAll = mockMkdirAll

				mockRename := func(old, newName string) error {
					if old == testResultsFilePath {
						// This is a test result file
						if strings.Contains(newName, runConfig.IntermediateArtifactsPath) {
							intermediateTestResults = append(intermediateTestResults, newName)
						}
					} else {
						// This is an additional artifact file
						if strings.Contains(newName, runConfig.IntermediateArtifactsPath) {
							intermediateAdditionalFiles = append(intermediateAdditionalFiles, newName)
						}
					}
					return nil
				}
				service.FileSystem.(*mocks.FileSystem).MockRename = mockRename

				mockGlobMany := func(patterns []string) ([]string, error) {
					globManyCalled = true
					if len(patterns) > 0 && patterns[0] == runConfig.AdditionalArtifactPaths[0] {
						return additionalArtifactFiles, nil
					}
					return []string{}, nil
				}
				service.FileSystem.(*mocks.FileSystem).MockGlobMany = mockGlobMany

				mockStat := func(name string) (iofs.FileInfo, error) {
					if name == runConfig.IntermediateArtifactsPath {
						return mocks.FileInfo{Dir: true}, nil
					}
					return nil, iofs.ErrNotExist
				}
				service.FileSystem.(*mocks.FileSystem).MockStat = mockStat

				mockGetwd := func() (string, error) {
					return "/test/working", nil
				}
				service.FileSystem.(*mocks.FileSystem).MockGetwd = mockGetwd
			})

			It("moves both test results and additional artifacts to intermediate directory", func() {
				Expect(err).ToNot(HaveOccurred())
				Expect(globManyCalled).To(BeTrue())

				Expect(intermediateTestResults).To(ContainElement(
					fmt.Sprintf("%s/original-attempt/__captain_working_directory/%s",
						runConfig.IntermediateArtifactsPath, testResultsFilePath)),
				)
				Expect(intermediateTestResults).To(ContainElement(
					fmt.Sprintf("%s/retry-1/command-1/__captain_working_directory/%s",
						runConfig.IntermediateArtifactsPath, testResultsFilePath)),
				)
				Expect(intermediateTestResults).To(ContainElement(
					fmt.Sprintf("%s/retry-2/command-1/__captain_working_directory/%s",
						runConfig.IntermediateArtifactsPath, testResultsFilePath)),
				)

				Expect(intermediateAdditionalFiles).To(ContainElement(
					fmt.Sprintf("%s/original-attempt/__captain_working_directory/coverage/lcov.info",
						runConfig.IntermediateArtifactsPath)),
				)
				Expect(intermediateAdditionalFiles).To(ContainElement(
					fmt.Sprintf("%s/original-attempt/__captain_working_directory/coverage/coverage.json",
						runConfig.IntermediateArtifactsPath)),
				)
				Expect(intermediateAdditionalFiles).To(ContainElement(
					fmt.Sprintf("%s/original-attempt/__captain_working_directory/reports/junit.xml",
						runConfig.IntermediateArtifactsPath)),
				)

				Expect(intermediateAdditionalFiles).To(ContainElement(
					fmt.Sprintf("%s/original-attempt/tmp/external/performance.json",
						runConfig.IntermediateArtifactsPath)),
				)

				Expect(intermediateAdditionalFiles).To(ContainElement(
					fmt.Sprintf("%s/retry-1/command-1/__captain_working_directory/coverage/lcov.info",
						runConfig.IntermediateArtifactsPath)),
				)
				Expect(intermediateAdditionalFiles).To(ContainElement(
					fmt.Sprintf("%s/retry-2/command-1/__captain_working_directory/coverage/lcov.info",
						runConfig.IntermediateArtifactsPath)),
				)

				Expect(intermediateAdditionalFiles).To(ContainElement(
					fmt.Sprintf("%s/retry-1/command-1/tmp/external/performance.json",
						runConfig.IntermediateArtifactsPath)),
				)
			})

			Context("when no additional artifacts are found", func() {
				BeforeEach(func() {
					additionalArtifactFiles = []string{}
				})

				It("still moves test results but no additional artifacts", func() {
					Expect(err).ToNot(HaveOccurred())

					Expect(intermediateTestResults).To(ContainElement(
						fmt.Sprintf("%s/original-attempt/__captain_working_directory/%s",
							runConfig.IntermediateArtifactsPath, testResultsFilePath)),
					)

					Expect(intermediateAdditionalFiles).To(BeEmpty())
				})
			})

			Context("validation", func() {
				It("requires intermediate artifacts path when additional artifact paths are specified", func() {
					invalidConfig := cli.RunConfig{
						Command:                 arg,
						TestResultsFileGlob:     testResultsFilePath,
						SuiteID:                 "test",
						AdditionalArtifactPaths: []string{"coverage/**/*"},
					}

					logger := zaptest.NewLogger(GinkgoT()).Sugar()
					err := invalidConfig.Validate(logger)
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("Missing intermediate artifacts path"))
				})
			})
		})
	})

	Context("when there are multiple frameworks parsed", func() {
		var parseCount int

		BeforeEach(func() {
			parseCount = 0

			mockGetExitStatusFromError := func(error) (int, error) {
				return 0, nil
			}
			service.TaskRunner.(*mocks.TaskRunner).MockGetExitStatusFromError = mockGetExitStatusFromError

			mockGlob := func(_ string) ([]string, error) {
				return []string{testResultsFilePath, testResultsFilePath}, nil
			}
			service.FileSystem.(*mocks.FileSystem).MockGlob = mockGlob

			service.ParseConfig.MutuallyExclusiveParsers[0].(*mocks.Parser).MockParse = func(_ io.Reader) (
				*v1.TestResults,
				error,
			) {
				parseCount++

				framework := v1.RubyRSpecFramework
				if parseCount == 2 {
					framework = v1.JavaScriptJestFramework
				}

				return &v1.TestResults{
					Framework: framework,
					Tests:     []v1.Test{},
				}, nil
			}
		})

		It("exits non-zero and logs an error", func() {
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(
				"Multiple frameworks detected. The captain CLI only works with one framework at a time",
			))
		})
	})

	Context("CreateRetryFilter", func() {
		var (
			cfg                                    cli.RunConfig
			apiConfig                              backend.RunConfiguration
			remainingFlakyFailures                 []v1.Test
			retries, flakyRetries, nonFlakyRetries int
		)

		BeforeEach(func() {
			cfg = cli.RunConfig{
				QuarantinedTestRetries: -1,
			}
			apiConfig = backend.RunConfiguration{}
			remainingFlakyFailures = []v1.Test{}
			retries = 0
			flakyRetries = 2
			nonFlakyRetries = 1
		})

		Context("when QuarantinedTestRetries is 0", func() {
			BeforeEach(func() {
				cfg.QuarantinedTestRetries = 0
				apiConfig.QuarantinedTests = []backend.QuarantinedTest{
					{
						Test: backend.Test{
							CompositeIdentifier: "quarantined-test -captain- /path/to/file.test",
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					},
				}
			})

			It("filters out quarantined tests when retries is 0", func() {
				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, retries, flakyRetries,
					nonFlakyRetries, 0)
				quarantinedTestName := "quarantined-test"
				nonQuarantinedTestName := "normal-test"

				quarantinedTest := v1.Test{
					ID:       &quarantinedTestName,
					Name:     quarantinedTestName,
					Location: &v1.Location{File: "/path/to/file.test"},
					Attempt: v1.TestAttempt{
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				}

				nonQuarantinedTest := v1.Test{
					ID:       &nonQuarantinedTestName,
					Name:     nonQuarantinedTestName,
					Location: &v1.Location{File: "/path/to/file.test"},
					Attempt: v1.TestAttempt{
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				}

				Expect(filter(quarantinedTest)).To(BeFalse(), "quarantined test should be filtered out when retries is 0")
				Expect(filter(nonQuarantinedTest)).To(BeTrue(), "non-quarantined test should not be filtered out")
			})

			It("allows non-failing tests to pass through", func() {
				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, retries, flakyRetries,
					nonFlakyRetries, 0)

				successfulTestName := "successful-test"
				successfulTest := v1.Test{
					ID:       &successfulTestName,
					Name:     successfulTestName,
					Location: &v1.Location{File: "/path/to/file.test"},
					Attempt: v1.TestAttempt{
						Status: v1.NewSuccessfulTestStatus(),
					},
				}

				Expect(filter(successfulTest)).To(BeFalse(), "successful test should be filtered out")
			})
		})

		Context("when QuarantinedTestRetries is 2", func() {
			BeforeEach(func() {
				cfg.QuarantinedTestRetries = 2
				apiConfig.QuarantinedTests = []backend.QuarantinedTest{
					{
						Test: backend.Test{
							CompositeIdentifier: "quarantined-test -captain- /path/to/file.test",
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					},
				}
			})

			It("allows quarantined tests to be retried up to the specified limit", func() {
				// Test with retries = 0 (should allow retry)
				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, 0, flakyRetries,
					nonFlakyRetries, 2)
				quarantinedTestName := "quarantined-test"
				quarantinedTest := v1.Test{
					ID:       &quarantinedTestName,
					Name:     quarantinedTestName,
					Location: &v1.Location{File: "/path/to/file.test"},
					Attempt: v1.TestAttempt{
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				}
				Expect(filter(quarantinedTest)).To(BeTrue(), "quarantined test should be retried when retries < limit")

				// Test with retries = 2 (should not allow retry)
				filter = service.CreateRetryFilter(apiConfig, remainingFlakyFailures, 2, flakyRetries,
					nonFlakyRetries, 2)
				Expect(filter(quarantinedTest)).To(BeFalse(), "quarantined test should not be retried when retries >= limit")
			})
		})

		Context("when QuarantinedTestRetries is -1 (default)", func() {
			BeforeEach(func() {
				cfg.QuarantinedTestRetries = -1
				apiConfig.QuarantinedTests = []backend.QuarantinedTest{
					{
						Test: backend.Test{
							CompositeIdentifier: "quarantined-test -captain- /path/to/file.test",
							IdentityComponents:  []string{"description", "file"},
							StrictIdentity:      true,
						},
					},
				}
			})

			It("does not filter out quarantined tests when retries is -1 (default)", func() {
				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, retries, flakyRetries,
					nonFlakyRetries, -1)

				quarantinedTestName := "quarantined-test"
				quarantinedTest := v1.Test{
					ID:       &quarantinedTestName,
					Name:     quarantinedTestName,
					Location: &v1.Location{File: "/path/to/file.test"},
					Attempt: v1.TestAttempt{
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				}

				Expect(filter(quarantinedTest)).To(BeTrue(),
					"quarantined test should not be filtered out when retries is -1 (default)")
			})
		})

		Context("when retry limits are exceeded", func() {
			BeforeEach(func() {
				cfg.QuarantinedTestRetries = -1
				retries = 2
				flakyRetries = 1
				nonFlakyRetries = 1
			})

			It("filters out flaky tests when flaky retry limit is exceeded", func() {
				flakyTestName := "flaky-test"
				remainingFlakyFailures = []v1.Test{
					{
						ID:       &flakyTestName,
						Name:     flakyTestName,
						Location: &v1.Location{File: "/path/to/file.test"},
					},
				}

				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, retries, flakyRetries,
					nonFlakyRetries, -1)

				flakyTest := v1.Test{
					ID:       &flakyTestName,
					Name:     flakyTestName,
					Location: &v1.Location{File: "/path/to/file.test"},
					Attempt: v1.TestAttempt{
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				}

				Expect(filter(flakyTest)).To(BeFalse(), "flaky test should be filtered out when retry limit exceeded")
			})

			It("filters out non-flaky tests when non-flaky retry limit is exceeded", func() {
				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, retries, flakyRetries,
					nonFlakyRetries, -1)

				nonFlakyTestName := "non-flaky-test"
				nonFlakyTest := v1.Test{
					ID:       &nonFlakyTestName,
					Name:     nonFlakyTestName,
					Location: &v1.Location{File: "/path/to/file.test"},
					Attempt: v1.TestAttempt{
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				}

				Expect(filter(nonFlakyTest)).To(BeFalse(), "non-flaky test should be filtered out when retry limit exceeded")
			})
		})

		Context("when two tests share a file, name, and lineage", func() {
			var (
				name                string
				column, flakyLine   int
				timedOutSiblingTest v1.Test
			)

			BeforeEach(func() {
				name = "runs the case"
				column = 1
				flakyLine = 10
				retries = 1
				flakyRetries = 2
				nonFlakyRetries = 1

				timedOutSiblingTest = v1.Test{
					Name:     name,
					Lineage:  []string{name},
					Location: &v1.Location{File: "each.test.ts"},
					Attempt: v1.TestAttempt{
						Status: v1.NewFailedTestStatus(nil, nil, nil),
					},
				}
			})

			It("does not give the flaky retry budget to the sibling of a flaky failure", func() {
				remainingFlakyFailures = []v1.Test{
					{
						Name:     name,
						Lineage:  []string{name},
						Location: &v1.Location{File: "each.test.ts", Line: &flakyLine, Column: &column},
					},
				}

				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, retries, flakyRetries,
					nonFlakyRetries, -1)

				Expect(filter(timedOutSiblingTest)).To(BeFalse(),
					"a test the backend never reported as flaky should use the non-flaky retry budget")
			})

			It("still gives the flaky retry budget to a flaky failure of its own", func() {
				remainingFlakyFailures = []v1.Test{timedOutSiblingTest}

				filter := service.CreateRetryFilter(apiConfig, remainingFlakyFailures, retries, flakyRetries,
					nonFlakyRetries, -1)

				Expect(filter(timedOutSiblingTest)).To(BeTrue(),
					"a flaky failure should use the flaky retry budget even without a line and column")
			})
		})
	})
})
