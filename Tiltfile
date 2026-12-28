# Disposable local cluster only. No production credentials are needed.
if k8s_context() != 'kind-graft-dev' or k8s_namespace() != 'default':
    fail('Use the default namespace of kind-graft-dev. See README.md for setup.')

password = str(local(
    "kubectl --context kind-graft-dev -n default get secret graft-connections --ignore-not-found -o go-template='{{.data.POSTGRES_PASSWORD | base64decode}}'",
    quiet=True,
)).strip()
if not password:
    password = str(local('openssl rand -hex 24', quiet=True)).strip()

k8s_yaml(encode_yaml({
    'apiVersion': 'v1',
    'kind': 'Secret',
    'metadata': {'name': 'graft-connections'},
    'stringData': {
        'POSTGRES_PASSWORD': password,
        'FERRETDB_URI': 'mongodb://postgres:%s@ferretdb:27017/?authMechanism=PLAIN' % password,
        'GRAFT_SOURCE_PG': 'postgres://postgres:%s@graft-backend:5432/postgres?sslmode=disable' % password,
        'DATABASE_URL': 'postgres://postgres:%s@graft-target:5432/postgres?sslmode=disable' % password,
    },
}))

k8s_yaml(encode_yaml({
    'apiVersion': 'v1',
    'kind': 'ConfigMap',
    'metadata': {'name': 'graft-fixtures'},
    'data': {
        'jsonplaceholder.json': str(read_file('operator/testdata/jsonplaceholder.json')),
        'LICENSE': str(read_file('operator/testdata/JSONPlaceholder.LICENSE')),
    },
}))

build_files = ['deploy/build.sh', 'deploy/Dockerfile']
custom_build('graft', './deploy/build.sh "$EXPECTED_REF"',
             deps=['.'], ignore=['operator', 'deploy/seed', 'docs', 'assets', '*.md', '*_test.go', '.git'],
             match_in_env_vars=True)
custom_build('graft-operator', 'cd operator && ./build.sh "$EXPECTED_REF"',
             deps=['operator', 'deploy/Dockerfile'], ignore=['*.md', '*.yaml', '*_test.go'])
custom_build('graft-seed', './deploy/build.sh "$EXPECTED_REF" ./deploy/seed',
             deps=['deploy/seed', 'go.mod', 'go.sum'] + build_files)

postgres = str(read_file('deploy/tilt-postgres.yaml'))
for name in ['graft-backend', 'graft-target']:
    k8s_yaml(blob(postgres.replace('DB_NAME', name)))
k8s_yaml(['deploy/tilt-source.yaml', 'operator/crd.yaml', 'operator/operator.yaml'])
k8s_resource('ferretdb', resource_deps=['graft-backend'], port_forwards=['27018:27017'])
k8s_resource('graft-target', port_forwards=['5433:5432'])
k8s_resource('seed-orders', resource_deps=['ferretdb'])
k8s_resource('graft-operator', resource_deps=['graft-target', 'ferretdb'])
local_resource('migrate-orders',
    cmd="""set -e
kubectl --context kind-graft-dev -n default apply -f operator/example.yaml
kubectl --context kind-graft-dev -n default wait --for=jsonpath='{.status.phase}'=Succeeded graftmigration/orders --timeout=2m
kubectl --context kind-graft-dev -n default exec deployment/graft-target -- psql -U postgres -c 'SELECT customer, qty, paid FROM orders_managed ORDER BY qty'""",
    resource_deps=['seed-orders', 'graft-operator'],
    trigger_mode=TRIGGER_MODE_MANUAL, auto_init=False)
local_resource('eval-jsonplaceholder',
    cmd="""set -e
kubectl --context kind-graft-dev -n default apply -f operator/testdata/jsonplaceholder.yaml
kubectl --context kind-graft-dev -n default wait --for=jsonpath='{.status.phase}'=Succeeded graftmigration/eval-users graftmigration/eval-todos --timeout=2m
cd operator
GRAFT_EVAL=1 go test -count=1 -run '^TestJSONPlaceholder$' -v""",
    resource_deps=['seed-orders', 'graft-operator'],
    trigger_mode=TRIGGER_MODE_MANUAL, auto_init=False)
