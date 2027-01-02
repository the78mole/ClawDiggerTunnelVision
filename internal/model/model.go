// Package model knows the language models that can be chosen. Without its price, a model has no effect on the limits, so
// others are not possible.
package model

// Names of the models for reviews.
//
// @relation(REV-016, REV-109, scope=line)
var Names = []string{"claude-sonnet-5-6", "claude-sonnet-5-5", "claude-opus-5-6", "claude-opus-5-5", "claude-fable-5-2"}

// Small models only write the reviewer's guide.
var Small = []string{"claude-haiku-5-5"}

// Efforts of a model.
var Efforts = []string{"low", "medium", "high", "xhigh", "max"}
