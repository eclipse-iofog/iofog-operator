package apis

import (
	"os"
	"testing"

	cpv3 "github.com/eclipse-iofog/iofog-operator/v3/apis/controlplanes/v3"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// "make test-flavors" runs this test with the linker flags of each build flavor.
func TestCRDGroupOfTheBuild(t *testing.T) {
	group := os.Getenv("EXPECT_CRD_GROUP")
	if group == "" {
		group = "datasance.com"
	}

	gvk := schema.GroupVersionKind{Group: group, Version: "v3", Kind: "ControlPlane"}
	kinds, _, err := InitClientScheme().ObjectKinds(&cpv3.ControlPlane{})
	require.NoError(t, err)
	require.Equal(t, []schema.GroupVersionKind{gvk}, kinds)

	crd := NewControlPlaneCustomResource()
	require.Equal(t, "controlplanes."+group, crd.Name)
	require.Equal(t, group, crd.Spec.Group)
}
