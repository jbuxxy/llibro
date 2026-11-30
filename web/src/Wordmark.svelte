<!-- The Llibro wordmark: the llama "ll" in amber, "ibro" in primary text. -->
<script lang="ts">
  let { size = 28 }: { size?: number } = $props()
</script>

<span class="wordmark" style:font-size="{size}px" aria-label="Llibro">
  <span class="ll">ll</span><span class="ibro">ibro</span>
</span>

<style>
  .wordmark {
    font-family: var(--font-display);
    letter-spacing: 0.05em;
    line-height: 1;
    text-transform: lowercase;
  }
  .ll {
    color: var(--accent-primary);
  }
  .ibro {
    color: var(--text-primary);
  }
</style>
