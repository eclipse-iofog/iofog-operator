# ControlPlane documentation

These pages document the `ControlPlane` custom resource and how the operator turns it into a running control plane. The repo [README](../../README.md) is the starting point and lists the same pages with install steps.

| Page | What it covers |
| --- | --- |
| [How the operator works](how-it-works.md) | The operator process, the status conditions and the Controller reconcile path |
| [ControlPlane CRD reference](controlplane-crd.md) | Every `spec` and `status` field, defaults, objects created and the environment variable mapping |
| [Router and NATS](router-and-nats.md) | Router and NATS workloads, certificates, configuration files and Controller registration |
| [Securing the cluster](securing-cluster.md) | Controller HTTPS, Router and NATS TLS, bring-your-own CA and CA import |

## Which TLS pattern to use

| Goal | Typical setup | Read |
| --- | --- | --- |
| Public Controller API over HTTPS on a cloud LoadBalancer | `services.controller.type: LoadBalancer`, `controller.https: true`, TLS Secret on the pod | [Pattern A](securing-cluster.md#pattern-a-loadbalancer-and-pod-tls) |
| HTTPS through an ingress controller (cert-manager, NGINX) | `services.controller.type: ClusterIP`, `ingresses.controller.host` and a TLS Secret on the Ingress | [Pattern B](securing-cluster.md#pattern-b-clusterip-and-ingress-tls) |
| Router and NATS mutual TLS for messaging | Operator-generated or pre-created Secrets in the ControlPlane namespace | [Router and NATS](router-and-nats.md) and [Router TLS Secrets](securing-cluster.md#router-tls-secrets) |
