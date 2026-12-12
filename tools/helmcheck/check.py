"""Check the chart's public defaults and an isolated, private second release."""

import json
import subprocess
import sys
import unittest

RELEASE = "twelvedata-hackathon"
GATEWAY_NS = "gateway-system"
GATEWAY = "gateway"
DIGEST = "sha256:" + "a" * 64


def render(release, *options):
    manifests = subprocess.check_output(
        ["helm", "template", release, CHART, "--namespace", "example", *options]
    )
    return json.loads(subprocess.check_output(
        ["yq", "eval-all", "-o=json", "[.]", "-"], input=manifests
    ))


def selector(release, component):
    return {"app.kubernetes.io/name": RELEASE, "app.kubernetes.io/instance": release,
            "app.kubernetes.io/component": component}


def peer(labels):
    return {"podSelector": {"matchLabels": labels}}


def tcp(port):
    return [{"protocol": "TCP", "port": port}]


class ChartTest(unittest.TestCase):
    def test_public(self):
        self.check_release(RELEASE, render(RELEASE), "twelvedata-hackathon-db", public=True)

    def test_private(self):
        docs = render("other", "--set", "route.enabled=false",
                      "--set", "postgres.existingSecret=other-db",
                      "--set", "engine.apiKeySecret.name=other-api,engine.apiKeySecret.key=api-key",
                      "--set", "image.repository=registry.example/app,image.tag=ignored",
                      "--set", f"image.digest={DIGEST},imagePullSecrets[0].name=registry")
        self.check_release("other", docs, "other-db", public=False)

    def check_release(self, release, docs, secret, public):
        engine, postgres = f"{release}-engine", f"{release}-postgres"
        expected = [("Deployment", engine), ("StatefulSet", postgres),
                    ("ConfigMap", f"{postgres}-init")]
        for name in (engine, postgres):
            expected.extend([("Service", name), ("NetworkPolicy", name)])
        if public:
            expected.append(("HTTPRoute", engine))

        # Reject duplicates, Secrets, extra claims and unintended exposure.
        keys = [(d["kind"], d["metadata"]["name"]) for d in docs]
        self.assertCountEqual(keys, expected)
        specs = {key: doc.get("spec") for key, doc in zip(keys, docs)}
        for doc in docs:
            self.assertEqual(doc["metadata"]["namespace"], "example")

        self.check_workload(specs, release, "Deployment", "engine", "example-app", 80, 8080)
        self.check_workload(specs, release, "StatefulSet", "postgres", "example-db", 5432, 5432)
        self.check_containers(specs["Deployment", engine], specs["StatefulSet", postgres],
                              postgres, secret, public)
        self.check_network(specs, release, engine, postgres, public)

    def check_workload(self, specs, release, kind, component, priority, port, target):
        name = f"{release}-{component}"
        labels = selector(release, component)
        workload = specs[kind, name]
        self.assertEqual(workload["replicas"], 1)
        self.assertEqual(workload["selector"], {"matchLabels": labels})
        self.assertTrue(labels.items() <= workload["template"]["metadata"]["labels"].items())
        pod = workload["template"]["spec"]
        self.assertEqual(pod["priorityClassName"], priority)
        self.assertEqual(pod["nodeSelector"]["topology.kubernetes.io/zone"], "example-zone")
        self.assertEqual(pod["nodeSelector"]["kubernetes.io/arch"], "amd64")
        self.assertFalse(pod["automountServiceAccountToken"])
        affinity = pod["affinity"]["podAntiAffinity"]
        preference, = affinity["preferredDuringSchedulingIgnoredDuringExecution"]
        term = preference["podAffinityTerm"]
        self.assertEqual(term["topologyKey"], "kubernetes.io/hostname")
        self.assertEqual(term["labelSelector"]["matchLabels"],
                         {"app.kubernetes.io/name": RELEASE, "app.kubernetes.io/instance": release})
        container, = pod["containers"]
        self.assertEqual(container["resources"]["requests"], {"cpu": "2", "memory": "4Gi"})
        self.assertEqual(container["resources"]["limits"], {"cpu": "4", "memory": "6Gi"})

        service = specs["Service", name]
        self.assertEqual(service["selector"], labels)
        self.assertEqual(service.get("type", "ClusterIP"), "ClusterIP")
        endpoint, = service["ports"]
        self.assertEqual((endpoint["port"], endpoint["targetPort"]), (port, target))
        policy = specs["NetworkPolicy", name]
        self.assertEqual(policy["podSelector"], {"matchLabels": labels})
        self.assertCountEqual(policy["policyTypes"], ["Ingress", "Egress"])

    def check_containers(self, deployment, stateful, postgres, secret, public):
        self.assertEqual(deployment["strategy"], {"type": "Recreate"})
        pod = deployment["template"]["spec"]
        self.assertEqual(pod["securityContext"]["runAsUser"], 65532)
        wait, = pod["initContainers"]
        app, = pod["containers"]
        self.assertIs(app["securityContext"]["readOnlyRootFilesystem"], True)
        self.assertEqual(app["command"] + app["args"], ["/engine", "serve"])
        if public:
            self.assertEqual(app["image"], "registry.example.com/alert-engine:twelvedata-hackathon-local")
        else:
            self.assertEqual(app["image"], f"registry.example/app@{DIGEST}")
            self.assertEqual(pod["imagePullSecrets"], [{"name": "registry"}])

        self.assertEqual(stateful["serviceName"], postgres)
        self.assertEqual(stateful["persistentVolumeClaimRetentionPolicy"],
                         {"whenDeleted": "Retain", "whenScaled": "Retain"})
        db, = stateful["template"]["spec"]["containers"]
        self.assertEqual(db["image"], "postgres:17-alpine")
        self.assertEqual(wait["image"], db["image"])
        claim, = stateful["volumeClaimTemplates"]
        self.assertEqual(claim["metadata"]["name"], "data")
        self.assertIn({"name": "data", "mountPath": "/var/lib/postgresql/data"}, db["volumeMounts"])
        self.assertEqual(claim["spec"]["accessModes"], ["ReadWriteOnce"])
        self.assertEqual(claim["spec"]["storageClassName"], "example-storage")
        self.assertEqual(claim["spec"]["resources"]["requests"]["storage"], "50Gi")

        for container, variable, key in (
            (wait, "PGPASSWORD", "engine-password"),
            (app, "PGPASSWORD", "engine-password"),
            (db, "POSTGRES_PASSWORD", "postgres-password"),
            (db, "POSTGRES_ENGINE_PASSWORD", "engine-password"),
        ):
            self.assertNotIn("envFrom", container)
            env, = [e for e in container["env"] if e["name"] == variable]
            self.assertNotIn("value", env)
            self.assertEqual(env["valueFrom"], {"secretKeyRef": {"name": secret, "key": key}})
        env = {e["name"]: e.get("value") for e in app["env"]}
        variable = "TWELVEDATA_API_KEY"
        self.assertCountEqual(env, ["HTTP_ADDR", "DATABASE_URL", "PGPASSWORD", variable])
        name, key = ("twelvedata-hackathon-api", variable) if public else ("other-api", "api-key")
        api_env, = [e for e in app["env"] if e["name"] == variable]
        self.assertEqual(api_env, {"name": variable, "valueFrom": {
            "secretKeyRef": {"name": name, "key": key, "optional": False}
        }})
        for workload in (deployment, stateful):
            spec = workload["template"]["spec"]
            for container in spec.get("initContainers", []) + spec["containers"]:
                if container is not app:
                    self.assertNotIn(variable, [e["name"] for e in container.get("env", [])])
                    self.assertNotIn(name, json.dumps(container))
            self.assertNotIn(name, json.dumps(spec.get("volumes", [])))
        self.assertEqual(env["HTTP_ADDR"], ":8080")
        self.assertEqual(env["DATABASE_URL"],
                         f"postgres://engine@{postgres}:5432/engine?sslmode=disable")

    def check_network(self, specs, release, engine, postgres, public):
        db_net = specs["NetworkPolicy", postgres]
        app_net = specs["NetworkPolicy", engine]
        self.assertEqual(db_net.get("egress", []), [])
        self.assertEqual(db_net["ingress"], [
            {"from": [peer(selector(release, "engine"))], "ports": tcp(5432)}
        ])
        egress = app_net["egress"]
        self.assertEqual(len(egress), 3)
        self.assertIn({"to": [peer(selector(release, "postgres"))], "ports": tcp(5432)}, egress)
        dns = peer({"k8s-app": "kube-dns"})
        dns["namespaceSelector"] = {"matchLabels": {"kubernetes.io/metadata.name": "kube-system"}}
        self.assertIn({"to": [dns], "ports": [{"protocol": "UDP", "port": 53}] + tcp(53)}, egress)
        https, = [rule for rule in egress if rule["ports"] == tcp(443)]
        destination, = https["to"]
        self.assertEqual(destination["ipBlock"]["cidr"], "0.0.0.0/0")
        self.assertCountEqual(destination["ipBlock"]["except"], [
            "0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
            "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
            "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
        ])
        if not public:
            self.assertEqual(app_net.get("ingress", []), [])
            return

        proxy = peer({"app.kubernetes.io/component": "proxy", "app.kubernetes.io/name": "envoy",
                      "gateway.envoyproxy.io/owning-gateway-name": GATEWAY,
                      "gateway.envoyproxy.io/owning-gateway-namespace": GATEWAY_NS})
        proxy["namespaceSelector"] = {"matchLabels": {"kubernetes.io/metadata.name": GATEWAY_NS}}
        self.assertEqual(app_net["ingress"], [{"from": [proxy], "ports": tcp(8080)}])
        route = specs["HTTPRoute", engine]
        self.assertEqual(route["hostnames"], ["alerts.example.com"])
        parent, = route["parentRefs"]
        self.assertEqual((parent["group"], parent["kind"]), ("gateway.networking.k8s.io", "Gateway"))
        self.assertEqual((parent["namespace"], parent["name"], parent["sectionName"]),
                         (GATEWAY_NS, GATEWAY, "https"))
        rule, = route["rules"]
        self.assertEqual(rule["matches"], [{"path": {"type": "PathPrefix", "value": "/"}}])
        self.assertEqual(rule["backendRefs"], [
            {"group": "", "kind": "Service", "name": engine, "port": 80, "weight": 1}
        ])


if __name__ == "__main__":
    CHART = sys.argv.pop(1)
    unittest.main()
