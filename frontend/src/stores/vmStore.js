import { defineStore } from 'pinia'
import { getOverview, dismissLaunch, getHostResources } from '../api/client.js'
import { recordMetrics, clearHistory, clearAllMetrics } from '../composables/useMetricsHistory.js'

// Manual refreshes after mutations may overlap the timer. Queue one follow-up
// so the last mutation is visible without running concurrent inventories.
const refreshes = new WeakMap()
const byName = entries => Object.assign(Object.create(null), entries)

export const useVmStore = defineStore('vms', {
  state: () => ({
    authenticated: false,
    vms: [],
    launches: [],  // in-progress or recently-failed launches
    selectedNode: null,  // null = host, string = VM name
    selectedVms: [],     // multi-select: array of VM names
    lastRefresh: null,
    loading: false,
    error: null,
    hostname: 'localhost',
    hostResources: null,  // { total_cpus, load_avg_1, ..., total_memory_mb, used_memory_mb, total_disk_mb, used_disk_mb }
    // Groups
    groups: [],           // ordered list of group names
    vmGroups: byName(),         // {vmName: groupName}
    expandedGroups: byName(),   // {groupName: bool} local UI state
    // Templates
    vmTemplates: byName(),       // {vmName: true}
    // Profiles
    profiles: [],
  }),

  getters: {
    selectedVm: (state) => state.vms.find(vm => vm.name === state.selectedNode),
    runningCount: (state) => state.vms.filter(vm => vm.state === 'Running').length,
    stoppedCount: (state) => state.vms.filter(vm => vm.state === 'Stopped').length,
    suspendedCount: (state) => state.vms.filter(vm => vm.state === 'Suspended').length,
    deletedCount: (state) => state.vms.filter(vm => vm.state === 'Deleted').length,
    totalCount: (state) => state.vms.length,
    // Only show launches for VMs not yet in the real VM list
    activeLaunches: (state) => {
      const vmNames = new Set(state.vms.map(vm => vm.name))
      return state.launches.filter(l => l.status === 'launching' && !vmNames.has(l.name))
    },
    launchingCount() { return this.activeLaunches.length },
    failedLaunches: (state) => state.launches.filter(l => l.status === 'failed'),
    selectedVmObjects: (state) => state.vms.filter(vm => state.selectedVms.includes(vm.name)),
    ungroupedVms: (state) => state.vms.filter(vm => !state.vmGroups[vm.name]),
    templateVms: (state) => state.vms.filter(vm => state.vmTemplates[vm.name]),
    isTemplate: (state) => (name) => !!state.vmTemplates[name],
  },

  actions: {
    groupedVms(groupName) {
      return this.vms.filter(vm => this.vmGroups[vm.name] === groupName)
    },

    groupSummary(groupName) {
      const vms = this.groupedVms(groupName)
      return {
        running: vms.filter(v => v.state === 'Running').length,
        stopped: vms.filter(v => v.state === 'Stopped').length,
        total: vms.length,
      }
    },

    fetchVMs() {
      const current = refreshes.get(this)
      if (current) {
        current.pending = true
        return current.promise
      }
      const refresh = { pending: false }
      refreshes.set(this, refresh)
      refresh.promise = this.refreshOverview(refresh)
      return refresh.promise
    },

    async refreshOverview(refresh) {
      this.loading = true
      try {
        do {
          refresh.pending = false
          try {
            const [overview, host] = await Promise.all([
              getOverview(),
              getHostResources().catch(() => null),
            ])
            if (refreshes.get(this) !== refresh) return
            this.applyOverview(overview, host)
            this.authenticated = true
          } catch (err) {
            if (refreshes.get(this) !== refresh) return
            this.error = err.message
          }
        } while (refresh.pending)
      } finally {
        if (refreshes.get(this) === refresh) {
          refreshes.delete(this)
          this.loading = false
        }
      }
    },

    applyOverview(overview, hostData) {
      if (!overview?.inventoryError && !Array.isArray(overview?.vms)) throw new Error('Invalid VM inventory')
      this.error = overview.inventoryError || null
      this.launches = overview.launches || []
      this.groups = overview.groups || []
      this.vmGroups = byName(overview.vmGroups)
      this.vmTemplates = byName(overview.templates)
      this.profiles = overview.profiles || []
      if (hostData) this.recordHostResources(hostData)
      // An unavailable inventory is not an empty one. Keep the last good VM
      // list, selections, charts and sample time until Multipass recovers.
      if (this.error) return

      const vms = overview.vms
      const launches = this.launches
      const launchingNames = new Set(launches.filter(l => l.status === 'launching').map(l => l.name))
      for (const vm of vms) {
        if (launchingNames.has(vm.name) && (!vm.state || vm.state === 'Unknown')) {
          vm.state = 'Creating'
        }
      }
      const names = new Set(vms.map(vm => vm.name))
      for (const vm of this.vms) {
        if (!names.has(vm.name)) clearHistory(vm.name)
      }
      this.selectedVms = this.selectedVms.filter(name => names.has(name))
      if (this.selectedNode && !this.selectedNode.startsWith('__') && !names.has(this.selectedNode) && !launchingNames.has(this.selectedNode)) {
        this.selectedNode = null
      }
      this.vms = vms
      this.lastRefresh = new Date()

      // Record metrics for running VMs
      for (const vm of vms) {
        if (vm.state === 'Running' && vm.load) {
          const loadParts = vm.load.split(' ').map(Number)
          const cpuLoad = loadParts.length >= 1 ? loadParts[0] : 0
          const memPct = vm.memory_total_raw ? (vm.memory_usage_raw / vm.memory_total_raw) * 100 : 0
          const diskPct = vm.disk_total_raw ? (vm.disk_usage_raw / vm.disk_total_raw) * 100 : 0
          recordMetrics(vm.name, { cpu: cpuLoad, memory: memPct, disk: diskPct })
        }
      }
    },

    recordHostResources(hostData) {
      this.hostResources = hostData
      const memPct = hostData.total_memory_mb ? (hostData.used_memory_mb / hostData.total_memory_mb) * 100 : 0
      const diskPct = hostData.total_disk_mb ? (hostData.used_disk_mb / hostData.total_disk_mb) * 100 : 0
      const cpu = hostData.platform === 'windows' ? hostData.cpu_usage_percent : hostData.load_avg_1
      recordMetrics('__host__', { cpu, memory: memPct, disk: diskPct })
    },

    endSession() {
      // Ignore a late response from the previous login, including its metrics.
      refreshes.delete(this)
      clearAllMetrics()
      const hostname = this.hostname
      this.$reset()
      this.hostname = hostname
    },

    async dismissFailedLaunch(name) {
      try {
        await dismissLaunch(name)
        this.launches = this.launches.filter(l => l.name !== name)
      } catch { /* ignore */ }
    },

    selectNode(name) {
      this.selectedNode = name
    },

    toggleVmSelection(name) {
      const idx = this.selectedVms.indexOf(name)
      if (idx >= 0) {
        this.selectedVms.splice(idx, 1)
      } else {
        this.selectedVms.push(name)
      }
    },

    selectAllVms() {
      this.selectedVms = this.vms.map(vm => vm.name)
    },

    clearSelection() {
      this.selectedVms = []
    },

    toggleGroupExpanded(name) {
      this.expandedGroups[name] = !this.expandedGroups[name]
    },

    expandAllGroups() {
      for (const g of this.groups) {
        this.expandedGroups[g] = true
      }
    },

    collapseAllGroups() {
      for (const g of this.groups) {
        this.expandedGroups[g] = false
      }
    },
  },
})
