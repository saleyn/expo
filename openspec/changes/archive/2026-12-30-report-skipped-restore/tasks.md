# Tasks

## 1. Controller

- [x] 1.1 Report what a restore skips from the gateway router, and verify with a
  table test of every edit of the route
- [x] 1.2 Set `RestoreSkipped`, send the Event and write the log line, and verify
  with a test that rewrites the route between an active split and its cleanup
- [x] 1.3 Keep the condition over a status conflict, and verify with a test that
  makes the write fail
- [x] 1.4 Give production equal weights instead of 0 when the record is deleted at 100
  percent, and verify with a test that fails without the fix

## 2. Documentation

- [x] 2.1 Correct the restore in `docs/architecture.md`, describe every kind of edit
  in the Gateway how-to, document the condition, and verify that the site builds in
  strict mode

## 3. Integration

- [x] 3.1 Run the unit, envtest, lint and end-to-end checks, and verify that all pass
