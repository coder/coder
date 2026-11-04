package provisionersdk

// FoundationMaxOutputsSize is the largest encoded size, in bytes, of a
// foundation's outputs as supplied to workspace builds in
// CODER_FOUNDATION_OUTPUTS: a JSON object mapping each output name to its
// value, type, and sensitivity. coderd enforces it when an Apply publishes a
// snapshot, and the Terraform provisioner checks the known values at Plan.
const FoundationMaxOutputsSize = 64 << 10
