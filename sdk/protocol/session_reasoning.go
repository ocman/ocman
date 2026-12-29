package protocol

// ReasoningSessionCapability lets a run choose the model's reasoning effort,
// such as "low" or "high", with the Reasoning field of SessionRunParams. Older
// hosts would ignore the field, so the plugin side refuses it rather than run
// at the platform default.
var ReasoningSessionCapability = Capability{Name: "session", Version: Version{Major: 1, Minor: 12}}
