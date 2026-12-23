helm template example ./demo --set pieces=3 > rendered.yaml
wc -c rendered.yaml
