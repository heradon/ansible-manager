# AssetKit integration

AssetKit (port 8081) is the leading asset/CMDB application. Ansible Manager (port 8080) only exchanges data through AssetKit's REST API. The applications keep separate databases, users, sessions and backups.

## AssetKit preparation

1. Add the global custom field:

   - Key: `ansible_enabled`
   - Label: `Ansible`
   - Type: boolean
   - Assigned to the asset types that may be managed by Ansible Manager

2. Create an API token with write scope, for example named `ansible-manager`.
   The plain token (`ak_...`) is shown once.

3. Mark the desired assets with **Ansible = true**.

The implementation has already added the field to all asset types. The 15 hosts of the existing `Debian` inventory were seeded as `physical_server` assets with:

- name and `ip_address` = the inventory IP
- `os` = Debian
- tags `ansible-managed`, `debian`
- `ansible_enabled` = true
- source/external ID `ansible-manager` / host IP

## Ansible Manager settings

Open **Settings → Asset management** and set:

| Field | Description |
|---|---|
| Enabled | Activates the five-minute background synchronization |
| AssetKit URL | Usually `http://127.0.0.1:8081` |
| API key | Write-scoped `ak_...` token; stored encrypted, blank keeps the existing key |
| SSH user | Default for newly imported hosts (`root`) |
| SSH port | Default for newly imported hosts (`22`) |
| Inventories | Every enabled AssetKit asset is added to each selected inventory |

Save before using **Test connection** or **Sync now**.

## Synchronization behavior

For every enabled asset, Ansible Manager writes/updates a host:

```yaml
192.168.11.160:
  ansible_host: 192.168.11.160
  ansible_port: 22
  ansible_user: root
  assetkit_managed: true
  assetkit_asset_id: <UUID>
  assetkit_asset_type: physical_server
  assetkit_external_id: <external id>
  assetkit_status: in_use
  assetkit_tags: [ansible-managed, debian]
  assetkit_last_inventory_at: <timestamp>
```

Rules:

- The host alias is the AssetKit asset name; if the name is not usable, the IP or asset UUID is used.
- Existing `ansible_user`, `ansible_port` and other manual variables are preserved.
- A host is updated in every group where it already exists. New hosts are added to the `all` group.
- A host is removed only if it has `assetkit_managed: true` and its asset is no longer enabled. Manual hosts are never removed.
- If AssetKit returns an error while reading an asset, removals are skipped for that run to avoid losing hosts due to a transient failure.
- The integration uses source `ansible-manager`; assets upserted through it get `last_inventory_at` and `inventory_source` automatically.

## Facts back to AssetKit

After each job in a selected inventory, Ansible Manager extracts selected facts from the Ansible Runner `fact_cache` and calls the AssetKit upsert API. The playbook must gather facts.

Mapped fields:

| AssetKit field | Ansible fact |
|---|---|
| `fqdn` | `ansible_fqdn` |
| `os` | `ansible_distribution` |
| `os_version` | `ansible_distribution_version` |
| `ram_mb` | `ansible_memtotal_mb` |
| `cpu_cores` | `ansible_processor_vcpus` |
| `cpu` | `ansible_processor` (model text; physical servers only) |
| `ip_address` | `ansible_default_ipv4.address` |
| `mac_address` | `ansible_default_ipv4.macaddress` |
| `manufacturer` | `ansible_system_vendor` |
| `model` | `ansible_product_name` |
| `serial_number` | `ansible_product_serial` |
| `firmware` | `ansible_bios_version` |
| `installed_software` | `ansible_facts.packages` after `package_facts` |

`container` assets receive `fqdn`, `ip_address` and `installed_software`. Other asset types are skipped for facts. Unknown/unsupported fields are not sent.

The installed software table uses the AssetKit columns `name`, `version`, and
`architecture`; duplicate package/version/architecture rows are removed.

## Playbooks

Do not call AssetKit from a playbook. Ansible Manager extracts facts from the
Ansible Runner fact cache after the job and updates AssetKit automatically.
A playbook only needs to gather facts:

```yaml
---
- name: Collect Ansible facts for AssetKit
  hosts: all
  gather_facts: true

  tasks:
    - name: Gather installed software packages
      ansible.builtin.package_facts:
        manager: auto

    - name: Show collected platform facts
      ansible.builtin.debug:
        msg: >-
          {{ inventory_hostname }}:
          {{ ansible_distribution }} {{ ansible_distribution_version }},
          {{ ansible_processor_vcpus }} vCPU,
          {{ ansible_memtotal_mb }} MB RAM,
          {{ ansible_facts.packages | default({}) | length }} packages
```

Do **not** put an AssetKit URL or API token in a playbook, and do not send
manual `uri` upserts. That duplicates the integration and creates assets under
the wrong source/external identifier. The previous `facts.yaml` did exactly
that and was replaced with the version above.

## Failure behavior

- AssetKit outages never change the result of an Ansible job.
- Fact extraction is best effort and logged; it runs asynchronously after the job.
- The last sync/facts status is shown in Settings.
- Ansible Manager never writes inventory content when AssetKit is unreachable.

## API

```text
GET  /api/v1/integrations/assetkit
PUT  /api/v1/integrations/assetkit
POST /api/v1/integrations/assetkit/test
POST /api/v1/integrations/assetkit/sync
```

All endpoints are administrator-only. The API key is never returned.
