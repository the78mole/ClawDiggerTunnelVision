# FreeRTOS

These rules apply to code that uses FreeRTOS, also in the variant of ESP-IDF. They extend `search.md`, above all EMB-01.

Look into `FreeRTOSConfig.h` or `sdkconfig` before you judge priorities, stack, ticks or hooks. If the file is not in the repository, name the setting as an open condition.

- **RTOS-01** Does an interrupt handler, or a function it calls, use an API function without `FromISR`? Is the flag for a woken task handed on at the end of the handler, so that the task does not wait for the next tick? [FREERTOS-SEMPHR] [FREERTOS-TASK]
- **RTOS-02** Does an interrupt that calls the API have a priority above `configMAX_SYSCALL_INTERRUPT_PRIORITY`? On Cortex-M a smaller number is the higher priority. Not every port supports this setting. [FREERTOS-CONFIG]
- **RTOS-03** Is the result of an API function that can fail ignored: creating a task or queue, sending, or taking with a time limit? After a timeout the code does not own the mutex and has no data. [CWE-252]
- **RTOS-04** Is shared data protected by a binary semaphore instead of a mutex, although tasks of different priority use it? Only the mutex passes on the priority. Is a mutex taken or given in an interrupt handler? [FREERTOS-SEMPHR]
- **RTOS-05** Is a mutex kept on an early return, or are two mutexes taken in different order? Is a plain mutex taken twice by the same task? [CWE-667] [FREERTOS-SEMPHR]
- **RTOS-06** Does code call a function that can block inside a critical section or while the scheduler is suspended? [FREERTOS-TASK]
- **RTOS-07** Is the stack size in the right unit? The kernel counts in words, ESP-IDF in bytes. Is there room for new local arrays, format functions or TLS? [FREERTOS-TASK] [ESP-RTOS]
- **RTOS-08** Does a task function return instead of deleting itself? Does a deleted task still hold memory, a mutex or a peripheral? The kernel only frees what it allocated itself, and only when the idle task runs. [FREERTOS-TASK]
- **RTOS-09** Does a task of high priority run without ever blocking, so that lower ones or the idle task starve? [FREERTOS-TASK] [ESP-WDT]
- **RTOS-10** Does a queue get a pointer to a local variable or to a buffer that is used again? A queue copies the element, but not what it points to. [CWE-416] [OWN]
- **RTOS-11** Do several tasks or interrupts write to one stream or message buffer, or read from it? Without protection only one writer and one reader are allowed. [FREERTOS-STREAM]
- **RTOS-12** Does the callback of a software timer block or work for long? All timers share one task. [FREERTOS-TIMERS]
- **RTOS-13** Is a time given in ticks although milliseconds are meant? Does `pdMS_TO_TICKS` give zero for a short time? Does a periodic task use a plain delay, although drift matters there? [FREERTOS-TASK] [OWN]
- **RTOS-14** Is a queue, semaphore or handle used by a task or an interrupt before it is created? [CWE-908]
- **RTOS-15** With two cores: does the code rely on priority or on switched-off interrupts to keep the other core out? That needs a spinlock or a mutex. [ESP-RTOS]
