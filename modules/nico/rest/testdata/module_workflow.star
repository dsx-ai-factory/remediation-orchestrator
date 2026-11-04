# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

def test_nicorest_pagination(maintenance_message):
    """List all machines across configured data halls and update one machine.

    Args:
        maintenance_message: string, message sent in the update body
    Returns:
        dict, typed machines, update response, and pagination metadata per hall
    """
    machines = []
    pagination = {}
    first_machine_data_hall = None

    for data_hall in nico.get_data_hall_contexts():
        if not data_hall.rest_enabled:
            continue

        hall_machines, hall_pagination = list_all_machines(data_hall.name, page_size = 1)
        if hall_machines and first_machine_data_hall == None:
            first_machine_data_hall = data_hall.name

        machines.extend(hall_machines)
        pagination[data_hall.name] = hall_pagination

    for machine in machines:
        if type(machine) != "nico.rest.Machine":
            fail("machine response lost its generated type")
        if machine.machineCapabilities[0].count != 9007199254740993:
            fail("nested integer response lost precision")

    updated = None
    count_exact = None
    if machines:
        response = nico.rest.update_machine(
            data_hall = first_machine_data_hall,
            request = nico.rest.UpdateMachineRequest(
                machineId = machines[0].id,
                body = nico.rest.MachineUpdateRequest(
                    setMaintenanceMode = True,
                    maintenanceMessage = maintenance_message,
                ),
            ),
        )
        updated = response.data
        if updated.maintenanceMessage != maintenance_message:
            fail("unexpected maintenance response")
        count_exact = str(machines[0].machineCapabilities[0].count)

    return {
        "machines": machines,
        "updated": updated,
        "pagination": pagination,
        "count_exact": count_exact,
    }

def list_all_machines(data_hall, page_size = 100):
    page = get_machine_page(data_hall, page_size = page_size)
    machines = list(page.data)

    total_pages = (page.pagination.total + page.pagination.page_size - 1) // page.pagination.page_size
    for page_number in range(page.pagination.page_number + 1, total_pages + 1):
        if not page.pagination.has_next:
            break

        page = get_machine_page(data_hall, page_number, page.pagination.page_size)
        machines.extend(page.data)

    return machines, page.pagination

def get_machine_page(data_hall, page_number = 1, page_size = 100):
    return nico.rest.get_all_machine(
        data_hall = data_hall,
        retry = nico.rest.retry_policy(
            maximum_attempts = 2,
            initial_interval = time.parse_duration("100ms"),
        ),
        request = nico.rest.GetAllMachineRequest(
            includeMetadata = False,
            pageNumber = page_number,
            pageSize = page_size,
            orderBy = "ID_ASC",
        ),
    )

register_workflow(test_nicorest_pagination)
