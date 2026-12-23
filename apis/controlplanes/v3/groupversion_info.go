// Package v3 contains API Schema definitions for the controlplanes v3 API group
// +kubebuilder:object:generate=true
// +groupName=datasance.com
package v3

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

// group is the CRD API group. Each build flavor sets its own at link time, with
// -ldflags "-X <this package>.group=<API group>".
var group = "datasance.com" //nolint:gochecknoglobals

var (
	// GroupVersion is group version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: group, Version: "v3"} //nolint:gochecknoglobals

	// SchemeBuilder is used to add go types to the GroupVersionKind scheme.
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion} //nolint:gochecknoglobals

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme //nolint:gochecknoglobals
)
