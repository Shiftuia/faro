package contract

// MaxCheckTimeoutS is the largest [dev.check] timeout_s a repo contract may declare, one owner for the schema's
// maximum (repo-contract.v1): core sizes a check run's wall budget from it and Prepare names a timeout past it. A
// test of contract/decode pins it to the schema.
const MaxCheckTimeoutS = 14400

// RoleImageWorkType is the one work type whose roles may bring their own toolchain image (a `[roles.<id>]`
// bridge's `image`); core reads it here because a work type is data and core never names one.
const RoleImageWorkType Key = "agent.run"
