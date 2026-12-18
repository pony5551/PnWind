<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useDark, useECharts } from "@pureadmin/utils";
import type { DashboardTrendItem } from "@/api/sysmgr/dashboard";

const props = defineProps<{
  data: DashboardTrendItem[];
}>();

const { isDark } = useDark();
const theme = computed(() => (isDark.value ? "dark" : "light"));
const chartRef = ref();
const { setOptions } = useECharts(chartRef, { theme });

function renderChart() {
  const dates = (props.data ?? []).map(i => i.date);
  const totals = (props.data ?? []).map(i => i.total);
  const auths = (props.data ?? []).map(i => i.auth);

  setOptions({
    backgroundColor: "transparent",
    tooltip: { trigger: "axis" },
    legend: {
      data: ["全部操作", "认证安全"],
      bottom: 0
    },
    grid: { top: 20, left: 42, right: 20, bottom: 38 },
    xAxis: {
      type: "category",
      data: dates,
      axisTick: { alignWithLabel: true }
    },
    yAxis: {
      type: "value",
      minInterval: 1
    },
    series: [
      {
        name: "全部操作",
        type: "bar",
        barMaxWidth: 28,
        itemStyle: { borderRadius: [4, 4, 0, 0], color: "#409EFF" },
        data: totals
      },
      {
        name: "认证安全",
        type: "line",
        smooth: true,
        itemStyle: { color: "#67C23A" },
        data: auths
      }
    ]
  });
}

watch(
  [() => props.data, isDark],
  () => {
    renderChart();
  },
  { immediate: true, deep: true }
);
</script>

<template>
  <div ref="chartRef" class="w-full h-72" />
</template>
