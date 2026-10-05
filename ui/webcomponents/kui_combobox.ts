// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// KUI Combobox Web Component
// A searchable dropdown select component with KUI styling

interface ComboboxOption {
    value: string
    label: string
    icon?: string
}

// Global event for combobox coordination
const KUI_COMBOBOX_OPENING_EVENT = 'kui-combobox-opening' as const

interface KuiComboboxOpeningEventDetail {
    combobox: KuiCombobox
}

type KuiComboboxOpeningEvent = CustomEvent<KuiComboboxOpeningEventDetail>

class KuiCombobox extends HTMLElement {
    private _input: HTMLInputElement | null = null
    private _inputWrapper: HTMLDivElement | null = null
    private _menu: HTMLElement | null = null
    private _chevron: HTMLElement | null = null
    private _isOpen = false
    private _options: ComboboxOption[] = []
    private _filteredOptions: ComboboxOption[] = []
    private _selectedValue: string | null = null
    private _selectedIndex = -1
    private _searchQuery = ''
    private _placeholder = 'Select item'
    private _boundHandleClickOutside: (event: MouseEvent) => void
    private _boundHandleKeyDown: (event: KeyboardEvent) => void
    private _boundHandleEscape: (event: KeyboardEvent) => void
    private _boundHandleOtherComboboxOpening: (event: Event) => void
    private _boundHandleInputFocus: () => void
    private _boundHandleInputInput: () => void

    constructor() {
        super()
        this._boundHandleClickOutside = this.handleClickOutside.bind(this)
        this._boundHandleKeyDown = this.handleKeyDown.bind(this)
        this._boundHandleEscape = this.handleEscape.bind(this)
        this._boundHandleOtherComboboxOpening =
            this.handleOtherComboboxOpening.bind(this)
        this._boundHandleInputFocus = this.handleInputFocus.bind(this)
        this._boundHandleInputInput = this.handleInputInput.bind(this)
    }

    static get observedAttributes(): string[] {
        return ['placeholder', 'value', 'disabled', 'size']
    }

    connectedCallback(): void {
        // Ensure proper display
        this.style.display = 'inline-block'
        this.style.position = 'relative'
        this.style.width = '100%'

        // Parse options from child elements or data attribute
        this.parseOptions()

        // Render the component
        this.render()

        // Set up event listeners
        this.setupEventListeners()

        // Listen for other comboboxes opening
        window.addEventListener(
            KUI_COMBOBOX_OPENING_EVENT,
            this._boundHandleOtherComboboxOpening
        )
    }

    disconnectedCallback(): void {
        // Clean up event listeners
        document.removeEventListener('click', this._boundHandleClickOutside)
        document.removeEventListener('keydown', this._boundHandleEscape)
        window.removeEventListener(
            KUI_COMBOBOX_OPENING_EVENT,
            this._boundHandleOtherComboboxOpening
        )

        if (this._input) {
            this._input.removeEventListener(
                'focus',
                this._boundHandleInputFocus
            )
            this._input.removeEventListener(
                'input',
                this._boundHandleInputInput
            )
            this._input.removeEventListener('keydown', this._boundHandleKeyDown)
        }
    }

    attributeChangedCallback(
        name: string,
        oldValue: string | null,
        newValue: string | null
    ): void {
        if (oldValue !== newValue) {
            if (name === 'placeholder' && this._input) {
                this._placeholder = newValue || 'Select item'
                this._input.placeholder = this._placeholder
            } else if (name === 'value') {
                this.setValue(newValue || '')
            } else if (name === 'disabled' && this._input) {
                this._input.disabled = newValue !== null
            } else if (name === 'size' && this._inputWrapper) {
                // Update size class
                this._inputWrapper.classList.remove('nv-input--size-small')
                if (newValue === 'small') {
                    this._inputWrapper.classList.add('nv-input--size-small')
                }
            }
        }
    }

    private parseOptions(): void {
        // First check for data-options attribute
        const dataOptions = this.getAttribute('data-options')
        if (dataOptions) {
            try {
                this._options = JSON.parse(dataOptions)
                this._filteredOptions = [...this._options]
                return
            } catch (e) {
                console.warn('Failed to parse data-options:', e)
            }
        }

        // Otherwise parse child elements
        const options: ComboboxOption[] = []
        const children = Array.from(this.children)

        children.forEach((child) => {
            if (child.tagName === 'KUI-COMBOBOX-OPTION') {
                const value =
                    child.getAttribute('value') || child.textContent || ''
                const label = child.textContent || ''
                const icon = child.getAttribute('icon') || undefined

                options.push({ value, label, icon })

                // Remove the child element as we'll render our own
                child.remove()
            }
        })

        this._options = options
        this._filteredOptions = [...options]
    }

    private render(): void {
        this._placeholder = this.getAttribute('placeholder') || 'Select item'
        const disabled = this.hasAttribute('disabled')
        const initialValue = this.getAttribute('value') || ''
        const size = this.getAttribute('size') || 'medium'

        // Clear existing content
        this.innerHTML = ''

        // Create input wrapper
        this._inputWrapper = document.createElement('div')
        const sizeClass = size === 'small' ? 'nv-input--size-small' : ''
        this._inputWrapper.className =
            `nv-input nv-input--kind-flat ${sizeClass} bg-white dark:bg-gray-800 border border-gray-200 dark:border-gray-700`.trim()
        this._inputWrapper.setAttribute('data-placeholder', 'true')
        this._inputWrapper.setAttribute('data-state', 'closed')

        // Create input content wrapper
        const inputContent = document.createElement('div')
        inputContent.className = 'nv-input-content'

        // Create input element
        this._input = document.createElement('input')
        this._input.className = 'nv-combobox-input'
        this._input.setAttribute('type', 'text')
        this._input.setAttribute('autocomplete', 'off')
        this._input.setAttribute('role', 'combobox')
        this._input.setAttribute('aria-autocomplete', 'list')
        this._input.setAttribute('aria-haspopup', 'listbox')
        this._input.setAttribute('aria-expanded', 'false')
        this._input.placeholder = this._placeholder
        this._input.disabled = disabled

        // Style the input to match KUI
        const inputFontSize = size === 'small' ? 'font-size: 0.875rem;' : ''
        this._input.style.cssText = `
            width: 100%;
            background: transparent;
            border: none;
            outline: none;
            ${inputFontSize}
            font-family: inherit;
            color: inherit;
        `

        inputContent.appendChild(this._input)
        this._inputWrapper.appendChild(inputContent)

        // Add chevron icon
        this._chevron = document.createElement('i')
        this._chevron.className =
            'nv-icon nv-animated-chevron nv-icons-line-chevron-down'
        this._chevron.setAttribute('role', 'img')
        this._chevron.setAttribute('aria-hidden', 'true')
        this._chevron.setAttribute('data-state', 'closed')
        this._inputWrapper.appendChild(this._chevron)

        // Create dropdown menu
        this._menu = document.createElement('div')
        this._menu.className =
            'nv-menu nv-combobox-content bg-white dark:bg-gray-800 border border-gray-200 dark:border-gray-700'
        this._menu.setAttribute('role', 'listbox')
        this._menu.setAttribute('data-side', 'bottom')
        this._menu.setAttribute('data-state', 'closed')
        this._menu.style.cssText = `
            position: absolute;
            z-index: 1060;
            width: 100%;
            max-height: 300px;
            overflow-y: auto;
            overflow-x: hidden;
            border-radius: 0.375rem;
            padding: 0.25rem;
            box-shadow: 0 10px 15px -3px rgba(0, 0, 0, 0.1), 0 4px 6px -2px rgba(0, 0, 0, 0.05);
            outline: none;
            opacity: 0;
            visibility: hidden;
            transform: scale(0.95);
            transform-origin: top center;
            pointer-events: none;
            transition: opacity 150ms cubic-bezier(0.4, 0, 0.2, 1), transform 150ms cubic-bezier(0.4, 0, 0.2, 1), visibility 0s 150ms;
            top: calc(100% + 16px);
        `

        // Append elements to component
        this.appendChild(this._inputWrapper)
        this.appendChild(this._menu)

        // Render options first
        this.renderOptions()

        // Set initial value if provided (after options are rendered)
        if (initialValue) {
            this.setValue(initialValue)
        }
    }

    private renderOptions(): void {
        if (!this._menu) return

        // Clear existing options
        this._menu.innerHTML = ''

        if (this._filteredOptions.length === 0) {
            const noResults = document.createElement('div')
            noResults.className = 'nv-menu-item-empty'
            noResults.style.cssText = `
                padding: 0.5rem 0.75rem;
                color: var(--text-color-secondary, #6b7280);
                font-size: 0.875rem;
                text-align: center;
            `
            noResults.textContent = 'No results found'
            this._menu.appendChild(noResults)
            return
        }

        // Add filtered options
        this._filteredOptions.forEach((option, _index) => {
            const menuItem = document.createElement('li')
            menuItem.className =
                'nv-menu-item hover:bg-gray-100 dark:hover:bg-gray-700'
            menuItem.setAttribute('role', 'option')
            menuItem.setAttribute('tabindex', '-1')
            menuItem.style.cssText = `
                display: flex;
                cursor: pointer;
                align-items: center;
                border-radius: 0.25rem;
                padding: 0.5rem 0.75rem;
                font-size: 0.875rem;
                line-height: 1.25rem;
                outline: none;
                transition: background-color 150ms;
            `

            // Add selected state
            if (option.value === this._selectedValue) {
                menuItem.setAttribute('aria-selected', 'true')
                menuItem.classList.add('bg-blue-100', 'dark:bg-blue-900')
            }

            // Create label container
            const label = document.createElement('div')
            label.className = 'nv-menu-item-label'

            // Add icon if present
            if (option.icon) {
                const iconSpan = document.createElement('span')
                iconSpan.style.marginRight = '0.5rem'
                iconSpan.textContent = option.icon
                label.appendChild(iconSpan)
            }

            // Add label text
            const labelText = document.createElement('span')
            labelText.textContent = option.label
            label.appendChild(labelText)

            menuItem.appendChild(label)

            // Add click handler
            menuItem.addEventListener('click', (e) => {
                e.stopPropagation()
                this.selectOption(option)
            })

            this._menu!.appendChild(menuItem)
        })
    }

    private setupEventListeners(): void {
        if (!this._input || !this._inputWrapper) return

        // Input focus opens dropdown
        this._input.addEventListener('focus', this._boundHandleInputFocus)

        // Input changes filter options
        this._input.addEventListener('input', this._boundHandleInputInput)

        // Keyboard navigation
        this._input.addEventListener('keydown', this._boundHandleKeyDown)

        // Restore selected value label on blur if no new selection
        this._input.addEventListener('blur', () => {
            // Small delay to allow click events to process first
            setTimeout(() => {
                if (!this._isOpen && this._selectedValue) {
                    const selectedOption = this._options.find((opt) => {
                        return opt.value === this._selectedValue
                    })
                    if (selectedOption && this._input) {
                        this._input.value = selectedOption.label
                    }
                }
            }, 200)
        })

        // Click on wrapper focuses input
        this._inputWrapper.addEventListener('click', (e) => {
            if (e.target !== this._input) {
                e.stopPropagation()
                this._input?.focus()
            }
        })
    }

    private handleInputFocus(): void {
        // Clear input to show placeholder and all options
        if (this._input && this._selectedValue) {
            this._input.value = ''
            this._searchQuery = ''
            this.filterOptions()
        }
        this.open()
    }

    private handleInputInput(): void {
        if (!this._input) return

        this._searchQuery = this._input.value.toLowerCase()
        this.filterOptions()

        // Open dropdown if closed
        if (!this._isOpen) {
            this.open()
        }
    }

    private filterOptions(): void {
        if (!this._searchQuery) {
            this._filteredOptions = [...this._options]
        } else {
            this._filteredOptions = this._options.filter((option) => {
                return (
                    option.label.toLowerCase().includes(this._searchQuery) ||
                    option.value.toLowerCase().includes(this._searchQuery)
                )
            })
        }

        this._selectedIndex = -1
        this.renderOptions()
    }

    private handleClickOutside(event: MouseEvent): void {
        const target = event.target as Node
        if (!this.contains(target)) {
            this.close()
        }
    }

    private handleEscape(event: KeyboardEvent): void {
        if (event.key === 'Escape' && this._isOpen) {
            event.preventDefault()
            this.close()
        }
    }

    private handleOtherComboboxOpening(event: Event): void {
        const customEvent = event as KuiComboboxOpeningEvent
        // Close this combobox if another combobox is opening
        if (customEvent.detail.combobox !== this && this._isOpen) {
            this.close()
        }
    }

    private handleKeyDown(event: KeyboardEvent): void {
        switch (event.key) {
            case 'ArrowDown':
                event.preventDefault()
                if (!this._isOpen) {
                    this.open()
                } else {
                    this.focusNextItem()
                }
                break
            case 'ArrowUp':
                event.preventDefault()
                if (this._isOpen) {
                    this.focusPreviousItem()
                }
                break
            case 'Enter':
                if (
                    this._isOpen &&
                    this._selectedIndex >= 0 &&
                    this._selectedIndex < this._filteredOptions.length
                ) {
                    event.preventDefault()
                    this.selectOption(
                        this._filteredOptions[this._selectedIndex]
                    )
                }
                break
            case 'Tab':
                // Let tab close the menu
                if (this._isOpen) {
                    this.close()
                }
                break
        }
    }

    private focusNextItem(): void {
        if (this._filteredOptions.length === 0) return

        this._selectedIndex =
            (this._selectedIndex + 1) % this._filteredOptions.length
        this.updateItemFocus()
    }

    private focusPreviousItem(): void {
        if (this._filteredOptions.length === 0) return

        this._selectedIndex =
            this._selectedIndex <= 0
                ? this._filteredOptions.length - 1
                : this._selectedIndex - 1
        this.updateItemFocus()
    }

    private updateItemFocus(): void {
        const items = this.getMenuItems()
        items.forEach((item, index) => {
            // Clear all background classes
            item.classList.remove(
                'bg-gray-100',
                'dark:bg-gray-700',
                'bg-blue-100',
                'dark:bg-blue-900'
            )

            if (index === this._selectedIndex) {
                item.classList.add('bg-gray-100', 'dark:bg-gray-700')
                item.setAttribute('data-active-item', 'true')
                // Scroll into view if needed
                item.scrollIntoView({ block: 'nearest' })
            } else {
                item.removeAttribute('data-active-item')
                const option = this._filteredOptions[index]
                if (option?.value === this._selectedValue) {
                    item.classList.add('bg-blue-100', 'dark:bg-blue-900')
                }
            }
        })
    }

    private getMenuItems(): HTMLElement[] {
        if (!this._menu) return []
        return Array.from(this._menu.querySelectorAll('.nv-menu-item'))
    }

    private selectOption(option: ComboboxOption): void {
        this._selectedValue = option.value

        // Update input display
        if (this._input) {
            this._input.value = option.label
        }

        // Dispatch change event
        const event = new CustomEvent('change', {
            detail: { value: option.value, label: option.label },
            bubbles: true,
            composed: true,
        })
        this.dispatchEvent(event)

        // Close dropdown
        this.close()
    }

    private open(): void {
        if (
            !this._input ||
            !this._menu ||
            !this._chevron ||
            !this._inputWrapper
        )
            return

        // Dispatch global event to close other comboboxes
        const openingEvent: KuiComboboxOpeningEvent = new CustomEvent(
            KUI_COMBOBOX_OPENING_EVENT,
            {
                detail: { combobox: this },
                bubbles: true,
                composed: true,
            }
        )
        window.dispatchEvent(openingEvent)

        this._isOpen = true

        // Update ARIA attributes
        this._input.setAttribute('aria-expanded', 'true')
        this._inputWrapper.setAttribute('data-state', 'open')
        this._chevron.setAttribute('data-state', 'open')
        this._menu.setAttribute('data-state', 'open')

        // Animate chevron rotation
        this._chevron.style.transform = 'rotate(180deg)'
        this._chevron.style.transition =
            'transform 200ms cubic-bezier(0.4, 0, 0.2, 1)'

        // Show menu with animation
        this._menu.style.pointerEvents = 'auto'
        this._menu.style.visibility = 'visible'
        this._menu.style.transition =
            'opacity 150ms cubic-bezier(0.4, 0, 0.2, 1), transform 150ms cubic-bezier(0.4, 0, 0.2, 1)'
        requestAnimationFrame(() => {
            if (this._menu) {
                this._menu.style.opacity = '1'
                this._menu.style.transform = 'scale(1)'
            }
        })

        // Add event listeners
        document.addEventListener('click', this._boundHandleClickOutside)
        document.addEventListener('keydown', this._boundHandleEscape)
    }

    private close(): void {
        if (
            !this._input ||
            !this._menu ||
            !this._chevron ||
            !this._inputWrapper
        )
            return

        this._isOpen = false
        this._selectedIndex = -1

        // Restore selected value to input
        if (this._selectedValue) {
            const selectedOption = this._options.find((opt) => {
                return opt.value === this._selectedValue
            })
            if (selectedOption && this._input) {
                this._input.value = selectedOption.label
            }
        } else {
            if (this._input) {
                this._input.value = ''
            }
        }

        // Reset search
        this._searchQuery = ''
        this._filteredOptions = [...this._options]
        this.renderOptions()

        // Update ARIA attributes
        this._input.setAttribute('aria-expanded', 'false')
        this._inputWrapper.setAttribute('data-state', 'closed')
        this._chevron.setAttribute('data-state', 'closed')
        this._menu.setAttribute('data-state', 'closed')

        // Animate chevron rotation back
        this._chevron.style.transform = 'rotate(0deg)'

        // Hide menu with animation
        this._menu.style.transition =
            'opacity 150ms cubic-bezier(0.4, 0, 0.2, 1), transform 150ms cubic-bezier(0.4, 0, 0.2, 1), visibility 0s 150ms'
        this._menu.style.opacity = '0'
        this._menu.style.transform = 'scale(0.95)'

        // Disable pointer events and hide after animation
        setTimeout(() => {
            if (this._menu) {
                this._menu.style.pointerEvents = 'none'
                this._menu.style.visibility = 'hidden'
            }
        }, 150)

        // Remove event listeners
        document.removeEventListener('click', this._boundHandleClickOutside)
        document.removeEventListener('keydown', this._boundHandleEscape)
    }

    // Public API methods
    public setValue(value: string): void {
        const option = this._options.find((opt) => {
            return opt.value === value
        })
        if (option) {
            this._selectedValue = value
            if (this._input) {
                this._input.value = option.label
            }
            // Reset search when value is set programmatically
            this._searchQuery = ''
            this._filteredOptions = [...this._options]
            this.renderOptions()
        } else if (value === '' || value === null) {
            // Handle empty/null values (reset selection)
            this._selectedValue = null
            if (this._input) {
                this._input.value = ''
            }
            this._searchQuery = ''
            this._filteredOptions = [...this._options]
            this.renderOptions()
        }
    }

    public getValue(): string | null {
        return this._selectedValue
    }

    public setOptions(options: ComboboxOption[]): void {
        this._options = options
        this._filteredOptions = [...options]
        this.renderOptions()
    }

    public openMenu(): void {
        this.open()
    }

    public closeMenu(): void {
        this.close()
    }
}

// Register the custom element
export default function registerKuiCombobox(): void {
    if (!customElements.get('kui-combobox')) {
        customElements.define('kui-combobox', KuiCombobox)
    }

    // Also register a simple option element for declarative usage
    if (!customElements.get('kui-combobox-option')) {
        customElements.define(
            'kui-combobox-option',
            class extends HTMLElement {}
        )
    }
}
